// Package compile lowers the supported typed subset into immutable IR.
package compile

import (
	"fmt"

	"github.com/pulseaiclub/lug/internal/ast"
	"github.com/pulseaiclub/lug/internal/ir"
	"github.com/pulseaiclub/lug/internal/types"
	lg "github.com/pulseaiclub/lug/runtime"
)

type TypeErrors struct{ Errors []types.Error }

func (e *TypeErrors) Error() string {
	if len(e.Errors) == 0 {
		return "lug: typed compilation failed"
	}
	return fmt.Sprintf("lug: typed compilation failed: %s", e.Errors[0].Error())
}

type UnsupportedError struct {
	Line int
	What string
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("lug: typed compilation does not support %s at line %d", e.What, e.Line)
}

type labelTarget struct {
	pc    int
	jumps []int
}

type builder struct {
	info           *types.Info
	name           string
	parent         *builder
	chunk          *ir.Chunk
	next, nextSlot int
	scopes         []map[string]int
	captures       map[string]int
	breaks         [][]int
	labelScopes    []map[string]*labelTarget
	unresolvedGoto []string
}

func Compile(file *ast.File, name string) (*ir.Chunk, error) {
	info := types.Analyze(file, name)
	if len(info.Errors) != 0 {
		return nil, &TypeErrors{Errors: append([]types.Error(nil), info.Errors...)}
	}
	b := newBuilder(name, nil, "", false)
	b.info = info
	b.pushLabelScope(file.Stmts)
	if err := b.stmts(file.Stmts); err != nil {
		return nil, err
	}
	b.finish(0)
	if err := b.checkUnresolvedGotos(); err != nil {
		return nil, err
	}
	return b.chunk, nil
}
func newBuilder(source string, parent *builder, fnName string, vararg bool) *builder {
	b := &builder{
		name:     source,
		parent:   parent,
		chunk:    &ir.Chunk{Source: source, Name: fnName, Vararg: vararg},
		captures: map[string]int{},
	}
	b.pushScope()
	return b
}
func (b *builder) finish(params int) {
	if len(b.chunk.Code) == 0 || b.chunk.Code[len(b.chunk.Code)-1].Op != ir.OpReturn {
		b.emit(ir.Instr{Op: ir.OpReturn, A: -1})
	}
	b.chunk.Regs = b.next
	b.chunk.Slots = b.nextSlot
	b.chunk.Params = params
	// Only request result slices for fixed calls when an instruction
	// actually consumes multiple values (pack expansion, pick or table tail).
	expanded := make([]bool, b.next)
	for i := len(b.chunk.Code) - 1; i >= 0; i-- {
		in := &b.chunk.Code[i]
		switch in.Op {
		case ir.OpPick:
			expanded[in.A] = true
		case ir.OpPack:
			if in.Expand {
				expanded[in.Args[len(in.Args)-1]] = true
			}
		case ir.OpTable:
			for _, field := range in.Fields {
				if field.Pack >= 0 {
					expanded[field.Pack] = true
				}
			}
		case ir.OpCallFixed:
			in.Expand = expanded[in.Dst]
		}
	}
	// Uncaptured slots live directly after the temporary registers. Only
	// escaping locals need indirection or fresh cells on loop re-entry.
	for i := range b.chunk.Code {
		in := &b.chunk.Code[i]
		switch in.Op {
		case ir.OpLoadLocal:
			if !b.chunk.Captured[in.A] {
				in.Op, in.A = ir.OpMove, b.next+in.A
			}
		case ir.OpStoreLocal, ir.OpBindLocal:
			if !b.chunk.Captured[in.A] {
				in.Op, in.Dst, in.A = ir.OpMove, b.next+in.A, in.B
				if in.A < 0 {
					in.Op = ir.OpConst // nil
				}
			}
		}
	}
}
func (b *builder) reg() int        { n := b.next; b.next++; return n }
func (b *builder) emit(i ir.Instr) { b.chunk.Code = append(b.chunk.Code, i) }
func (b *builder) pushScope()      { b.scopes = append(b.scopes, make(map[string]int)) }
func (b *builder) popScope()       { b.scopes = b.scopes[:len(b.scopes)-1] }

func (b *builder) pushLabelScope(stmts []ast.Stmt) {
	labels := make(map[string]*labelTarget)
	for _, stmt := range stmts {
		if label, ok := stmt.(*ast.LabelStmt); ok {
			labels[label.Name] = &labelTarget{pc: -1}
		}
	}
	b.labelScopes = append(b.labelScopes, labels)
}
func (b *builder) popLabelScope() { b.labelScopes = b.labelScopes[:len(b.labelScopes)-1] }
func (b *builder) visibleLabel(name string) *labelTarget {
	for i := len(b.labelScopes) - 1; i >= 0; i-- {
		if label, ok := b.labelScopes[i][name]; ok {
			return label
		}
	}
	return nil
}
func (b *builder) checkUnresolvedGotos() error {
	if len(b.unresolvedGoto) != 0 {
		return &UnsupportedError{0, "unresolved goto " + b.unresolvedGoto[0]}
	}
	return nil
}
func (b *builder) defineLabel(name string) {
	label := b.labelScopes[len(b.labelScopes)-1][name]
	label.pc = len(b.chunk.Code)
	for _, pc := range label.jumps {
		b.patch(pc, label.pc)
	}
}
func (b *builder) emitGoto(name string, line int) {
	pc := b.emitJump(ir.OpJump, line)
	label := b.visibleLabel(name)
	if label == nil {
		b.unresolvedGoto = append(b.unresolvedGoto, name)
		return
	}
	if label.pc >= 0 {
		b.patch(pc, label.pc)
		return
	}
	label.jumps = append(label.jumps, pc)
}

// Each declaration owns a slot, even when it shadows a name in the same
// block. Earlier instructions and captures still refer to the old slot.
func (b *builder) declare(name string) int {
	s := b.nextSlot
	b.nextSlot++
	b.chunk.Captured = append(b.chunk.Captured, false)
	b.chunk.SlotTypes = append(b.chunk.SlotTypes, 0)
	b.scopes[len(b.scopes)-1][name] = s
	return s
}

// ref returns the local/capture location for name. Captures are cells, so a
// nested function observes writes made by all closures sharing the cell.
func (b *builder) ref(name string) (bool, int) {
	for i := len(b.scopes) - 1; i >= 0; i-- {
		if s, ok := b.scopes[i][name]; ok {
			return false, s
		}
	}
	if b.parent == nil {
		return false, -1
	}
	if c, ok := b.captures[name]; ok {
		return true, c
	}
	parentCapture, idx := b.parent.ref(name)
	if idx < 0 {
		return false, -1
	}
	c := len(b.chunk.Captures)
	b.captures[name] = c
	cap := ir.Capture{Name: name}
	if parentCapture {
		cap.Parent = idx
		cap.Mask = b.parent.chunk.Captures[idx].Mask
		cap.Slot = -1
	} else {
		cap.Slot = idx
		b.parent.chunk.Captured[idx] = true
		cap.Mask = b.parent.chunk.SlotTypes[idx]
		cap.Parent = -1
	}
	b.chunk.Captures = append(b.chunk.Captures, cap)
	return true, c
}
func (b *builder) load(name string, line int) (int, error) {
	cap, idx := b.ref(name)
	r := b.reg()
	if idx < 0 {
		b.emit(ir.Instr{Op: ir.OpLoadGlobal, Line: line, Dst: r, Name: name})
	} else if cap {
		b.emit(ir.Instr{Op: ir.OpLoadCapture, Line: line, Dst: r, A: idx})
	} else {
		b.emit(ir.Instr{Op: ir.OpLoadLocal, Line: line, Dst: r, A: idx})
	}
	return r, nil
}
func (b *builder) store(name string, line, src int) {
	cap, idx := b.ref(name)
	if idx < 0 {
		b.emit(ir.Instr{Op: ir.OpStoreGlobal, Line: line, Name: name, A: src})
	} else if cap {
		b.emit(ir.Instr{Op: ir.OpStoreCapture, Line: line, A: idx, B: src})
	} else {
		b.emit(ir.Instr{Op: ir.OpStoreLocal, Line: line, A: idx, B: src})
	}
}

func (b *builder) stmt(s ast.Stmt) error {
	switch x := s.(type) {
	case *ast.TypeAliasStmt:
		return nil
	case *ast.LocalStmt:
		values, err := b.values(x.Vals, len(x.Names), x.Line)
		if err != nil {
			return err
		}
		for i, n := range x.Names {
			s := b.declare(n)
			v := values[i]
			if constraints := b.info.Locals[x]; i < len(constraints) {
				mask := kindMask(constraints[i].Deref())
				b.chunk.SlotTypes[s] = mask
				if i < len(x.Vals) || len(x.Vals) > 0 && isMulti(x.Vals[len(x.Vals)-1]) {
					b.guard(mask, v, x.Line)
				}
			}
			b.emit(ir.Instr{Op: ir.OpBindLocal, Line: x.Line, A: s, B: v})
		}
		return nil
	case *ast.LocalFuncStmt:
		s := b.declare(x.Name)
		b.chunk.SlotTypes[s] = 1 << lg.KindFunction
		p, err := b.function(x.Name, x.Params, x.Vararg, x.Body, x.ParamAnno, x.VarargAnno, x.Rets, x.RetVararg)
		if err != nil {
			return err
		}
		// Bind before capture so recursion uses this execution's cell.
		b.emit(ir.Instr{Op: ir.OpBindLocal, Line: x.Line, A: s, B: -1})
		r := b.reg()
		b.emit(ir.Instr{Op: ir.OpClosure, Line: x.Line, Dst: r, Proto: p})
		b.emit(ir.Instr{Op: ir.OpStoreLocal, Line: x.Line, A: s, B: r})
		return nil
	case *ast.FuncStmt:
		if x.Method != "" {
			obj, err := b.expr(x.Target)
			if err != nil {
				return err
			}
			p, err := b.function(x.Method, x.Params, x.Vararg, x.Body, x.ParamAnno, x.VarargAnno, x.Rets, x.RetVararg)
			if err != nil {
				return err
			}
			r := b.reg()
			b.emit(ir.Instr{Op: ir.OpClosure, Line: x.Line, Dst: r, Proto: p})
			k := b.constv(lg.String(x.Method))
			b.emit(ir.Instr{Op: ir.OpSetIndex, Line: x.Line, A: obj, B: k, C: r})
			return nil
		}
		p, err := b.function("", x.Params, x.Vararg, x.Body, x.ParamAnno, x.VarargAnno, x.Rets, x.RetVararg)
		if err != nil {
			return err
		}
		r := b.reg()
		b.emit(ir.Instr{Op: ir.OpClosure, Line: x.Line, Dst: r, Proto: p})
		if t, ok := x.Target.(*ast.NameExpr); ok {
			b.store(t.Name, x.Line, r)
			return nil
		}
		t, ok := x.Target.(*ast.IndexExpr)
		if !ok {
			return &UnsupportedError{x.Line, "function target"}
		}
		obj, err := b.expr(t.Obj)
		if err != nil {
			return err
		}
		key, err := b.expr(t.Key)
		if err != nil {
			return err
		}
		b.emit(ir.Instr{Op: ir.OpSetIndex, Line: x.Line, A: obj, B: key, C: r})
		return nil
	case *ast.AssignStmt:
		return b.assign(x)
	case *ast.CallStmt:
		_, err := b.expr(x.Call)
		return err
	case *ast.DoStmt:
		return b.block(x.Body)
	case *ast.IfStmt:
		return b.ifStmt(x)
	case *ast.WhileStmt:
		return b.whileStmt(x)
	case *ast.BreakStmt:
		if len(b.breaks) == 0 {
			return &UnsupportedError{x.Line, "break outside a loop"}
		}
		j := b.emitJump(ir.OpJump, x.Line)
		b.breaks[len(b.breaks)-1] = append(b.breaks[len(b.breaks)-1], j)
		return nil
	case *ast.ReturnStmt:
		if len(x.Vals) == 1 && !isMulti(x.Vals[0]) {
			r, err := b.expr(x.Vals[0])
			if err != nil {
				return err
			}
			b.emit(ir.Instr{Op: ir.OpReturn, Line: x.Line, A: r})
			return nil
		}
		p, err := b.list(x.Vals)
		if err != nil {
			return err
		}
		b.emit(ir.Instr{Op: ir.OpReturn, Line: x.Line, A: p, Expand: true})
		return nil
	case *ast.RepeatStmt:
		return b.repeatStmt(x)
	case *ast.NumForStmt:
		return b.numForStmt(x)
	case *ast.GenForStmt:
		return b.genForStmt(x)
	case *ast.GotoStmt:
		b.emitGoto(x.Label, x.Line)
		return nil
	case *ast.LabelStmt:
		b.defineLabel(x.Name)
		return nil
	default:
		return &UnsupportedError{lineOfStmt(s), fmt.Sprintf("%T", s)}
	}
}
func (b *builder) assign(x *ast.AssignStmt) error {
	type target struct {
		name           string
		indexed        bool
		cap            bool
		slot, obj, key int
	}
	ts := make([]target, len(x.Targets))
	for i, t := range x.Targets {
		switch v := t.(type) {
		case *ast.NameExpr:
			cap, s := b.ref(v.Name)
			if s < 0 {
				ts[i] = target{name: v.Name, slot: -1}
			} else {
				ts[i] = target{cap: cap, slot: s}
			}
		case *ast.IndexExpr:
			o, e := b.expr(v.Obj)
			if e != nil {
				return e
			}
			k, e := b.expr(v.Key)
			if e != nil {
				return e
			}
			ts[i] = target{indexed: true, obj: o, key: k}
		default:
			return &UnsupportedError{x.Line, "assignment target"}
		}
	}
	values, err := b.values(x.Vals, len(ts), x.Line)
	if err != nil {
		return err
	}
	for i, t := range ts {
		v := values[i]
		if t.indexed {
			b.guard(b.fieldMask(x.Targets[i].(*ast.IndexExpr)), v, x.Line)
			b.emit(ir.Instr{Op: ir.OpSetIndex, Line: x.Line, A: t.obj, B: t.key, C: v})
			continue
		}
		if t.slot < 0 {
			b.guard(kindMask(b.info.ExprTypes[x.Targets[i]]), v, x.Line)
			b.emit(ir.Instr{Op: ir.OpStoreGlobal, Line: x.Line, Name: t.name, A: v})
		} else if t.cap {
			b.guard(b.chunk.Captures[t.slot].Mask, v, x.Line)
			b.emit(ir.Instr{Op: ir.OpStoreCapture, Line: x.Line, A: t.slot, B: v})
		} else {
			b.guard(b.chunk.SlotTypes[t.slot], v, x.Line)
			b.emit(ir.Instr{Op: ir.OpStoreLocal, Line: x.Line, A: t.slot, B: v})
		}
	}
	return nil
}
func (b *builder) block(x *ast.Block) error {
	b.pushScope()
	b.pushLabelScope(x.Stmts)
	defer b.popScope()
	defer b.popLabelScope()
	return b.stmts(x.Stmts)
}
func (b *builder) stmts(stmts []ast.Stmt) error {
	for _, s := range stmts {
		if err := b.stmt(s); err != nil {
			return err
		}
	}
	return nil
}
func (b *builder) emitJump(op ir.Op, line int) int {
	b.emit(ir.Instr{Op: op, Line: line, Target: -1})
	return len(b.chunk.Code) - 1
}
func (b *builder) patch(pc, t int) { b.chunk.Code[pc].Target = t }
func (b *builder) ifStmt(x *ast.IfStmt) error {
	var ends []int
	for i, c := range x.Conds {
		r, e := b.expr(c)
		if e != nil {
			return e
		}
		f := b.emitJump(ir.OpJumpIfFalse, exprLine(c))
		b.chunk.Code[f].A = r
		if e = b.block(x.Blocks[i]); e != nil {
			return e
		}
		ends = append(ends, b.emitJump(ir.OpJump, x.Line))
		b.patch(f, len(b.chunk.Code))
	}
	if x.Else != nil {
		if e := b.block(x.Else); e != nil {
			return e
		}
	}
	for _, p := range ends {
		b.patch(p, len(b.chunk.Code))
	}
	return nil
}
func (b *builder) repeatStmt(x *ast.RepeatStmt) error {
	// The until condition sees locals declared in the body.
	b.pushScope()
	b.pushLabelScope(x.Body.Stmts)
	defer b.popScope()
	defer b.popLabelScope()
	start := len(b.chunk.Code)
	bs := len(b.breaks)
	b.breaks = append(b.breaks, nil)
	if err := b.stmts(x.Body.Stmts); err != nil {
		return err
	}
	c, err := b.expr(x.Cond)
	if err != nil {
		return err
	}
	out := b.emitJump(ir.OpJumpIfTrue, x.Line)
	b.chunk.Code[out].A = c
	b.emit(ir.Instr{Op: ir.OpJump, Line: x.Line, Target: start})
	end := len(b.chunk.Code)
	b.patch(out, end)
	for _, p := range b.breaks[bs] {
		b.patch(p, end)
	}
	b.breaks = b.breaks[:bs]
	return nil
}

func (b *builder) numForStmt(x *ast.NumForStmt) error {
	init, err := b.expr(x.Init)
	if err != nil {
		return err
	}
	in := b.reg()
	b.emit(ir.Instr{Op: ir.OpToNumber, Line: x.Line, Dst: in, A: init, Name: "initial value"})
	limitExpr, err := b.expr(x.Limit)
	if err != nil {
		return err
	}
	limit := b.reg()
	b.emit(ir.Instr{Op: ir.OpToNumber, Line: x.Line, Dst: limit, A: limitExpr, Name: "limit"})
	step := b.reg()
	if x.Step == nil {
		one := b.constv(lg.Number(1))
		b.emit(ir.Instr{Op: ir.OpMove, Dst: step, A: one})
	} else {
		stepExpr, e := b.expr(x.Step)
		if e != nil {
			return e
		}
		b.emit(ir.Instr{Op: ir.OpToNumber, Line: x.Line, Dst: step, A: stepExpr, Name: "step"})
	}
	check := b.emitJump(ir.OpJump, x.Line)
	b.pushScope()
	b.pushLabelScope(x.Body.Stmts)
	defer b.popScope()
	defer b.popLabelScope()
	varSlot := b.declare(x.Var)
	b.chunk.SlotTypes[varSlot] = 1 << lg.KindNumber
	startBody := len(b.chunk.Code)
	b.emit(ir.Instr{Op: ir.OpBindLocal, Line: x.Line, A: varSlot, B: in})
	bs := len(b.breaks)
	b.breaks = append(b.breaks, nil)
	if err := b.stmts(x.Body.Stmts); err != nil {
		return err
	}
	b.emit(ir.Instr{Op: ir.OpNumForNext, Line: x.Line, A: in, B: limit, C: step, Target: startBody})
	end := len(b.chunk.Code)
	b.chunk.Code[check] = ir.Instr{Op: ir.OpNumForCheck, Line: x.Line, A: in, B: limit, C: step, Target: end}
	for _, p := range b.breaks[bs] {
		b.patch(p, end)
	}
	b.breaks = b.breaks[:bs]
	return nil
}

func (b *builder) genForStmt(x *ast.GenForStmt) error {
	p, err := b.list(x.Exprs)
	if err != nil {
		return err
	}
	fn := b.reg()
	state := b.reg()
	ctrl := b.reg()
	b.emit(ir.Instr{Op: ir.OpPick, Dst: fn, A: p, B: 0})
	b.emit(ir.Instr{Op: ir.OpPick, Dst: state, A: p, B: 1})
	b.emit(ir.Instr{Op: ir.OpPick, Dst: ctrl, A: p, B: 2})
	start := len(b.chunk.Code)
	args := b.reg()
	b.emit(ir.Instr{Op: ir.OpPack, Dst: args, Args: []int{state, ctrl}})
	rets := b.reg()
	b.emit(ir.Instr{Op: ir.OpCall, Line: x.Line, Dst: rets, A: fn, Pack: args})
	b.emit(ir.Instr{Op: ir.OpPick, Dst: ctrl, A: rets, B: 0})
	out := b.emitJump(ir.OpJumpIfNil, x.Line)
	b.chunk.Code[out].A = ctrl
	b.pushScope()
	b.pushLabelScope(x.Body.Stmts)
	defer b.popScope()
	defer b.popLabelScope()
	for i, name := range x.Names {
		slot := b.declare(name)
		v := b.reg()
		b.emit(ir.Instr{Op: ir.OpPick, Dst: v, A: rets, B: i})
		if i < len(x.Annos) {
			mask := b.annotation(x.Annos[i])
			b.chunk.SlotTypes[slot] = mask
			b.guard(mask, v, x.Line)
		}
		b.emit(ir.Instr{Op: ir.OpBindLocal, Line: x.Line, A: slot, B: v})
	}
	bs := len(b.breaks)
	b.breaks = append(b.breaks, nil)
	if err := b.stmts(x.Body.Stmts); err != nil {
		return err
	}
	b.emit(ir.Instr{Op: ir.OpJump, Line: x.Line, Target: start})
	end := len(b.chunk.Code)
	b.patch(out, end)
	for _, p := range b.breaks[bs] {
		b.patch(p, end)
	}
	b.breaks = b.breaks[:bs]
	return nil
}

func (b *builder) whileStmt(x *ast.WhileStmt) error {
	start := len(b.chunk.Code)
	c, e := b.expr(x.Cond)
	if e != nil {
		return e
	}
	out := b.emitJump(ir.OpJumpIfFalse, x.Line)
	b.chunk.Code[out].A = c
	bs := len(b.breaks)
	b.breaks = append(b.breaks, nil)
	if e = b.block(x.Body); e != nil {
		return e
	}
	b.emit(ir.Instr{Op: ir.OpJump, Line: x.Line, Target: start})
	end := len(b.chunk.Code)
	b.patch(out, end)
	for _, p := range b.breaks[bs] {
		b.patch(p, end)
	}
	b.breaks = b.breaks[:bs]
	return nil
}

func (b *builder) expr(e ast.Expr) (int, error) {
	switch x := e.(type) {
	case *ast.NilExpr:
		return b.constv(lg.Nil), nil
	case *ast.BoolExpr:
		return b.constv(lg.Bool(x.Val)), nil
	case *ast.NumberExpr:
		return b.constv(lg.Number(x.Val)), nil
	case *ast.StringExpr:
		return b.constv(lg.String(x.Val)), nil
	case *ast.NameExpr:
		return b.load(x.Name, x.Line)
	case *ast.ParenExpr:
		return b.expr(x.X)
	case *ast.IndexExpr:
		a, e := b.expr(x.Obj)
		if e != nil {
			return 0, e
		}
		k, e := b.expr(x.Key)
		if e != nil {
			return 0, e
		}
		r := b.reg()
		b.emit(ir.Instr{Op: ir.OpIndex, Line: x.Line, Dst: r, A: a, B: k})
		b.guard(b.fieldMask(x), r, x.Line)
		return r, nil
	case *ast.CallExpr:
		return b.call(x.Fn, x.Args, x.Line)
	case *ast.MethodExpr:
		return b.method(x)
	case *ast.FuncExpr:
		p, e := b.function("", x.Params, x.Vararg, x.Body, x.ParamAnno, x.VarargAnno, x.Rets, x.RetVararg)
		if e != nil {
			return 0, e
		}
		r := b.reg()
		b.emit(ir.Instr{Op: ir.OpClosure, Line: x.Line, Dst: r, Proto: p})
		return r, nil
	case *ast.VarargExpr:
		r := b.reg()
		b.emit(ir.Instr{Op: ir.OpVararg, Line: x.Line, Dst: r})
		return r, nil
	case *ast.TableExpr:
		return b.table(x)
	case *ast.UnExpr:
		a, e := b.expr(x.X)
		if e != nil {
			return 0, e
		}
		r := b.reg()
		b.emit(ir.Instr{Op: ir.OpUnary, Line: x.Line, Dst: r, A: a, Unary: int(x.Op)})
		return r, nil
	case *ast.BinExpr:
		if x.Op == ast.OpAnd || x.Op == ast.OpOr {
			left, e := b.expr(x.L)
			if e != nil {
				return 0, e
			}
			out := b.reg()
			b.emit(ir.Instr{Op: ir.OpMove, Line: x.Line, Dst: out, A: left})
			branch := ir.OpJumpIfFalse
			if x.Op == ast.OpOr {
				branch = ir.OpJumpIfTrue
			}
			jump := b.emitJump(branch, x.Line)
			b.chunk.Code[jump].A = left
			right, err := b.expr(x.R)
			if err != nil {
				return 0, err
			}
			b.emit(ir.Instr{Op: ir.OpMove, Dst: out, A: right})
			end := len(b.chunk.Code)
			b.patch(jump, end)
			return out, nil
		}
		a, e := b.expr(x.L)
		if e != nil {
			return 0, e
		}
		bb, e := b.expr(x.R)
		if e != nil {
			return 0, e
		}
		r := b.reg()
		op := ir.OpBinary
		if x.Op >= ast.OpAdd && x.Op <= ast.OpPow && b.info.ExprTypes[x.L].Deref() == types.Number && b.info.ExprTypes[x.R].Deref() == types.Number {
			op = ir.OpNumber
		}
		b.emit(ir.Instr{Op: op, Line: x.Line, Dst: r, A: a, B: bb, Binary: int(x.Op)})
		return r, nil
	}
	return 0, &UnsupportedError{exprLine(e), fmt.Sprintf("%T", e)}
}
func (b *builder) call(fn ast.Expr, args []ast.Expr, line int) (int, error) {
	f, e := b.expr(fn)
	if e != nil {
		return 0, e
	}
	if (len(args) == 1 || len(args) == 2) && !isMulti(args[len(args)-1]) {
		regs, err := b.values(args, len(args), line)
		if err != nil {
			return 0, err
		}
		r := b.reg()
		b.emit(ir.Instr{Op: ir.OpCallFixed, Line: line, Dst: r, A: f, Args: regs})
		return r, nil
	}
	p, e := b.list(args)
	if e != nil {
		return 0, e
	}
	r := b.reg()
	b.emit(ir.Instr{Op: ir.OpCall, Line: line, Dst: r, A: f, Pack: p})
	return r, nil
}
func (b *builder) method(x *ast.MethodExpr) (int, error) {
	obj, e := b.expr(x.Obj)
	if e != nil {
		return 0, e
	}
	k := b.constv(lg.String(x.Name))
	fn := b.reg()
	b.emit(ir.Instr{Op: ir.OpIndex, Line: x.Line, Dst: fn, A: obj, B: k})
	args := []int{obj}
	for _, a := range x.Args {
		r, e := b.expr(a)
		if e != nil {
			return 0, e
		}
		args = append(args, r)
	}
	ap := b.reg()
	b.emit(ir.Instr{Op: ir.OpPack, Dst: ap, Args: args, Expand: len(args) > 0 && len(x.Args) > 0 && isMulti(x.Args[len(x.Args)-1])})
	r := b.reg()
	b.emit(ir.Instr{Op: ir.OpCall, Line: x.Line, Dst: r, A: fn, Pack: ap})
	return r, nil
}
func (b *builder) table(x *ast.TableExpr) (int, error) {
	fs := make([]ir.TableField, 0, len(x.Fields))
	idx := 1
	for i, f := range x.Fields {
		k := -1
		if f.Key != nil {
			var e error
			k, e = b.expr(f.Key)
			if e != nil {
				return 0, e
			}
		}
		v, e := b.expr(f.Val)
		if e != nil {
			return 0, e
		}
		pack := -1
		if f.Key == nil && i == len(x.Fields)-1 && isMulti(f.Val) {
			pack = v
		}
		fs = append(fs, ir.TableField{Key: k, Value: v, Pack: pack, Index: idx})
		if f.Key == nil {
			idx++
		}
	}
	r := b.reg()
	b.emit(ir.Instr{Op: ir.OpTable, Line: x.Line, Dst: r, Fields: fs, A: idx - 1, B: len(fs) - (idx - 1)})
	return r, nil
}
func isMulti(e ast.Expr) bool {
	switch e.(type) {
	case *ast.CallExpr, *ast.MethodExpr, *ast.VarargExpr:
		return true
	}
	return false
}

// values evaluates all RHS expressions before storing any result. A fixed
// width list needs no runtime pack unless its last expression must expand.
func (b *builder) values(es []ast.Expr, count, line int) ([]int, error) {
	regs := make([]int, count)
	for i, e := range es {
		r, err := b.expr(e)
		if err != nil {
			return nil, err
		}
		if i < count {
			regs[i] = r
		}
	}
	for i := len(es); i < count; i++ {
		if len(es) > 0 && isMulti(es[len(es)-1]) {
			regs[i] = b.pick(regs[len(es)-1], i-len(es)+1, line)
		} else {
			regs[i] = b.constv(lg.Nil)
		}
	}
	return regs, nil
}

func (b *builder) list(es []ast.Expr) (int, error) {
	rs := make([]int, len(es))
	for i, e := range es {
		r, err := b.expr(e)
		if err != nil {
			return 0, err
		}
		rs[i] = r
	}
	r := b.reg()
	b.emit(ir.Instr{Op: ir.OpPack, Dst: r, Args: rs, Expand: len(rs) > 0 && isMulti(es[len(es)-1])})
	return r, nil
}
func (b *builder) pick(pack, i, line int) int {
	r := b.reg()
	b.emit(ir.Instr{Op: ir.OpPick, Line: line, Dst: r, A: pack, B: i})
	return r
}
func (b *builder) function(name string, params []string, vararg bool, body *ast.Block, annos []ast.Type, tail ast.Type, rets []ast.Type, retTail ast.Type) (*ir.Chunk, error) {
	p := newBuilder(b.name, b, name, vararg)
	p.info = b.info
	p.pushLabelScope(body.Stmts)
	for i, n := range params {
		slot := p.declare(n)
		if i < len(annos) {
			p.chunk.SlotTypes[slot] = b.annotation(annos[i])
		}
	}
	p.chunk.Returns = b.masks(rets)
	p.chunk.ArgTail, p.chunk.RetTail = b.annotation(tail), b.annotation(retTail)
	if err := p.stmts(body.Stmts); err != nil {
		return nil, err
	}
	p.finish(len(params))
	if err := p.checkUnresolvedGotos(); err != nil {
		return nil, err
	}
	return p.chunk, nil
}
func (b *builder) constv(v lg.Value) int {
	r := b.reg()
	b.emit(ir.Instr{Op: ir.OpConst, Dst: r, Value: v})
	return r
}
func lineOfStmt(s ast.Stmt) int {
	switch x := s.(type) {
	case *ast.LocalStmt:
		return x.Line
	case *ast.AssignStmt:
		return x.Line
	case *ast.CallStmt:
		return x.Line
	case *ast.ReturnStmt:
		return x.Line
	case *ast.DoStmt:
		return x.Line
	case *ast.WhileStmt:
		return x.Line
	case *ast.IfStmt:
		return x.Line
	case *ast.NumForStmt:
		return x.Line
	case *ast.GenForStmt:
		return x.Line
	case *ast.FuncStmt:
		return x.Line
	case *ast.LocalFuncStmt:
		return x.Line
	case *ast.BreakStmt:
		return x.Line
	case *ast.GotoStmt:
		return x.Line
	case *ast.LabelStmt:
		return x.Line
	}
	return 0
}
func exprLine(e ast.Expr) int {
	switch x := e.(type) {
	case *ast.NilExpr:
		return x.Line
	case *ast.BoolExpr:
		return x.Line
	case *ast.NumberExpr:
		return x.Line
	case *ast.StringExpr:
		return x.Line
	case *ast.NameExpr:
		return x.Line
	case *ast.IndexExpr:
		return x.Line
	case *ast.CallExpr:
		return x.Line
	case *ast.MethodExpr:
		return x.Line
	case *ast.FuncExpr:
		return x.Line
	case *ast.TableExpr:
		return x.Line
	case *ast.BinExpr:
		return x.Line
	case *ast.UnExpr:
		return x.Line
	case *ast.ParenExpr:
		return x.Line
	case *ast.VarargExpr:
		return x.Line
	}
	return 0
}
