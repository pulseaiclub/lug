// Package vm executes typed IR chunks.
package vm

import (
	"strings"

	"github.com/pulseaiclub/lug/internal/ast"
	"github.com/pulseaiclub/lug/internal/ir"
	lg "github.com/pulseaiclub/lug/runtime"
)

const maxDepth = 20000

type cell struct{ v lg.Value }
type closure struct {
	proto    *ir.Chunk
	captures []*cell
	defEnv   *lg.Env
}

type state struct {
	env      *lg.Env
	proto    *ir.Chunk
	slots    []*cell
	captures []*cell
}

// Chunk returns a reusable runtime function adapter for c.
func Chunk(c *ir.Chunk) lg.Fn {
	return func(env *lg.Env, args []lg.Value) []lg.Value {
		// A host can run a pure chunk without providing globals. Give it
		// a private depth counter too, so recursion remains bounded.
		if env == nil {
			env = lg.NewCore()
		}
		return invoke(c, env, args, nil, true, nil)
	}
}

// A fixed call borrows space for one result from its caller. Host-facing
// calls pass nil so their returned slices are always independently owned.
func invoke(c *ir.Chunk, env *lg.Env, args []lg.Value, captures []*cell, top bool, dst *lg.Value) []lg.Value {
	if env != nil {
		env.CheckOpen()
		n, depth := env.EnterDepthCounter()
		defer depth.Add(-1)
		if n > maxDepth {
			lg.Errorf("%s: stack overflow (typed call depth exceeds %d)", c.Source, maxDepth)
		}
	}
	var tok lg.FrameToken
	if env != nil {
		if top {
			tok = env.PushChunkToken(c.Source)
		} else {
			tok = env.PushFrameToken(c.Source, c.Name)
		}
		defer env.PopFrameToken(tok)
	}
	s := &state{env: env, proto: c, captures: captures}
	// Keep the usual small frame on the Go stack. Captured values live
	// separately, so escaping closures never pin an entire frame.
	var regs [24]lg.Value
	var packs [24][]lg.Value
	r, p := regs[:], packs[:]
	if size := c.Regs + c.Slots; size > len(r) {
		r = make([]lg.Value, size)
	}
	if c.Regs > len(p) {
		p = make([][]lg.Value, c.Regs)
	}
	for i, captured := range c.Captured {
		var v lg.Value
		if i < c.Params {
			v = lg.Arg(args, i)
			guard(c.SlotTypes[i], v, c.Source, "argument", i+1)
		}
		if captured {
			if s.slots == nil {
				s.slots = make([]*cell, c.Slots)
			}
			s.slots[i] = &cell{v: v}
		} else if i < c.Params {
			r[c.Regs+i] = v
		}
	}
	if c.ArgTail != 0 {
		for i := c.Params; i < len(args); i++ {
			guard(c.ArgTail, args[i], c.Source, "argument", i+1)
		}
	}
	pack, single := execute(s, r, p, args)
	out := pack
	if single >= 0 {
		out = r[single : single+1]
	}
	for i, mask := range c.Returns {
		guard(mask, lg.Arg(out, i), c.Source, "result", i+1)
	}
	if c.RetTail != 0 {
		for i := len(c.Returns); i < len(out); i++ {
			guard(c.RetTail, out[i], c.Source, "result", i+1)
		}
	}
	if dst != nil {
		*dst = lg.Pick(out, 0)
		return nil
	}
	if single >= 0 {
		return []lg.Value{r[single]}
	}
	return pack
}

func guard(mask ir.KindMask, v lg.Value, source, what string, index int) {
	if mask != 0 && mask&(1<<v.Kind()) == 0 {
		guardError(mask, v, source, what, index)
	}
}

func guardError(mask ir.KindMask, v lg.Value, source, what string, index int) {
	var kinds []string
	for k := lg.KindNil; k <= lg.KindThread; k++ {
		if mask&(1<<k) != 0 {
			kinds = append(kinds, k.String())
		}
	}
	lg.Errorf("%s: type error at %s %d: expected %s, got %s", source, what, index, strings.Join(kinds, " | "), v.Type())
}
func (s *state) local(i int) *cell   { return s.slots[i] }
func (s *state) capture(i int) *cell { return s.captures[i] }

func (cl *closure) fixedCall(env *lg.Env, n int, a, b lg.Value) lg.Value {
	if env == nil {
		env = cl.defEnv
	}
	args := [2]lg.Value{a, b}
	var dst lg.Value
	invoke(cl.proto, env, args[:n], cl.captures, false, &dst)
	return dst
}

// Return either a multi-value pack or the index of a single result. Never
// return a view of r: the register array belongs to the current stack frame.
func execute(s *state, r []lg.Value, packs [][]lg.Value, args []lg.Value) ([]lg.Value, int) {
	for pc := 0; pc < len(s.proto.Code); pc++ {
		in := &s.proto.Code[pc]
		switch in.Op {
		case ir.OpGuard:
			guard(in.Mask, r[in.A], s.proto.Source, "line", in.Line)
		case ir.OpConst:
			r[in.Dst] = in.Value
		case ir.OpLoadLocal:
			r[in.Dst] = s.local(in.A).v
		case ir.OpStoreLocal:
			s.local(in.A).v = r[in.B]
		case ir.OpLoadCapture:
			r[in.Dst] = s.capture(in.A).v
		case ir.OpStoreCapture:
			s.capture(in.A).v = r[in.B]
		case ir.OpMove:
			r[in.Dst] = r[in.A]
		case ir.OpBindLocal:
			v := lg.Nil
			if in.B >= 0 {
				v = r[in.B]
			}
			s.slots[in.A] = &cell{v: v}
		case ir.OpToNumber:
			n, ok := lg.ToNumber(r[in.A])
			if !ok {
				lg.Errorf("bad 'for' %s (number expected, got %s)", in.Name, r[in.A].Type())
			}
			r[in.Dst] = lg.Number(n)
		case ir.OpNumForCheck, ir.OpNumForNext:
			// OpToNumber validated these private loop registers on entry.
			v, limit, step := r[in.A].Num(), r[in.B].Num(), r[in.C].Num()
			next := in.Op == ir.OpNumForNext
			if next {
				v += step
				r[in.A] = lg.Number(v)
			} else if step == 0 {
				lg.ErrorString("'for' step is zero")
			}
			within := (step > 0 && v <= limit) || (step < 0 && v >= limit)
			if within == next {
				pc = in.Target - 1
			}
		case ir.OpJumpIfNil:
			if r[in.A].IsNil() {
				pc = in.Target - 1
			}
		case ir.OpLoadGlobal:
			if s.env == nil {
				r[in.Dst] = lg.Nil
			} else {
				r[in.Dst] = s.env.Get(in.Name)
			}
		case ir.OpStoreGlobal:
			if s.env != nil {
				s.env.Set(in.Name, r[in.A])
			}
		case ir.OpIndex:
			r[in.Dst] = lg.Index(s.env, r[in.A], r[in.B])
		case ir.OpSetIndex:
			lg.SetIndex(s.env, r[in.A], r[in.B], r[in.C])
		case ir.OpTable:
			t := lg.TableVal(lg.NewTableCap(in.A, in.B))
			for _, f := range in.Fields {
				if f.Pack >= 0 {
					lg.ExtendArray(t.Table(), packs[f.Pack], f.Index)
				} else {
					key := lg.Number(float64(f.Index))
					if f.Key >= 0 {
						key = r[f.Key]
					}
					lg.SetIndex(s.env, t, key, r[f.Value])
				}
			}
			r[in.Dst] = t
		case ir.OpClosure:
			cs := make([]*cell, len(in.Proto.Captures))
			for i, c := range in.Proto.Captures {
				if c.Slot >= 0 {
					cs[i] = s.local(c.Slot)
				} else {
					cs[i] = s.capture(c.Parent)
				}
			}
			cl := &closure{proto: in.Proto, captures: cs, defEnv: s.env}
			r[in.Dst] = lg.NewFixedClosure(func(env *lg.Env, args []lg.Value) []lg.Value {
				if env == nil {
					env = cl.defEnv
				}
				return invoke(cl.proto, env, args, cl.captures, false, nil)
			}, in.Proto.Name, cl.fixedCall)
		case ir.OpVararg:
			packs[in.Dst] = append([]lg.Value(nil), lg.Tail(args, s.proto.Params)...)
			r[in.Dst] = lg.Pick(packs[in.Dst], 0)
		case ir.OpPack:
			out := make([]lg.Value, 0, len(in.Args))
			for i, a := range in.Args {
				if in.Expand && i == len(in.Args)-1 {
					out = append(out, packs[a]...)
				} else {
					out = append(out, r[a])
				}
			}
			packs[in.Dst] = out
		case ir.OpPick:
			r[in.Dst] = lg.Pick(packs[in.A], in.B)
		case ir.OpJump:
			pc = in.Target - 1
		case ir.OpJumpIfFalse:
			if !lg.Truth(r[in.A]) {
				pc = in.Target - 1
			}
		case ir.OpJumpIfTrue:
			if lg.Truth(r[in.A]) {
				pc = in.Target - 1
			}
		case ir.OpUnary:
			r[in.Dst] = unary(s.env, in.Unary, r[in.A])
		case ir.OpNumber:
			a, b := r[in.A], r[in.B]
			if !a.IsNumber() || !b.IsNumber() {
				// Dynamic tables and host overrides can invalidate inference.
				r[in.Dst] = binary(s.env, in.Binary, a, b)
				continue
			}
			x, y := a.Num(), b.Num()
			var n float64
			switch ast.BinOp(in.Binary) {
			case ast.OpAdd:
				n = x + y
			case ast.OpSub:
				n = x - y
			case ast.OpMul:
				n = x * y
			case ast.OpDiv:
				n = x / y
			case ast.OpIDiv:
				n = lg.IDivNum(x, y)
			case ast.OpMod:
				n = lg.ModNum(x, y)
			case ast.OpPow:
				n = lg.PowNum(x, y)
			}
			r[in.Dst] = lg.Number(n)
		case ir.OpBinary:
			r[in.Dst] = binary(s.env, in.Binary, r[in.A], r[in.B])
		case ir.OpCall, ir.OpCallFixed:
			if s.env != nil {
				s.env.SetCallLine(in.Line)
			}
			args := packs[in.Pack]
			if in.Op == ir.OpCallFixed {
				a, b := r[in.Args[0]], lg.Nil
				if len(in.Args) == 2 {
					b = r[in.Args[1]]
				}
				if v, ok := lg.TryCallFixed(s.env, r[in.A], len(in.Args), a, b, in.Expand); ok {
					r[in.Dst] = v
					if in.Expand {
						packs[in.Dst] = []lg.Value{v}
					}
					continue
				}
				if len(in.Args) == 1 {
					args = []lg.Value{a}
				} else {
					args = []lg.Value{a, b}
				}
			}
			vals := lg.Call(s.env, r[in.A], args)
			packs[in.Dst] = vals
			r[in.Dst] = lg.Pick(vals, 0)
		case ir.OpReturn:
			if in.Expand {
				return packs[in.A], -1
			}
			return nil, in.A
		}
	}
	return nil, -1
}

func unary(env *lg.Env, op int, v lg.Value) lg.Value {
	switch ast.UnOp(op) {
	case ast.UnNeg:
		return lg.Unm(env, v)
	case ast.UnNot:
		return lg.Bool(!lg.Truth(v))
	case ast.UnLen:
		return lg.Len(env, v)
	case ast.UnBnot:
		return lg.BitNot(env, v)
	}
	lg.Errorf("unsupported unary operator")
	return lg.Nil
}

func binary(env *lg.Env, op int, a, b lg.Value) lg.Value {
	switch ast.BinOp(op) {
	case ast.OpLT:
		return lg.Bool(lg.LT(env, a, b))
	case ast.OpGT:
		return lg.Bool(lg.LT(env, b, a))
	case ast.OpLE:
		return lg.Bool(lg.LE(env, a, b))
	case ast.OpGE:
		return lg.Bool(lg.LE(env, b, a))
	case ast.OpNE:
		return lg.Bool(!lg.EQ(env, a, b))
	case ast.OpEQ:
		return lg.Bool(lg.EQ(env, a, b))
	case ast.OpBor:
		return lg.BitOr(env, a, b)
	case ast.OpBxor:
		return lg.BitXor(env, a, b)
	case ast.OpBand:
		return lg.BitAnd(env, a, b)
	case ast.OpShl:
		return lg.Shl(env, a, b)
	case ast.OpShr:
		return lg.Shr(env, a, b)
	case ast.OpConcat:
		return lg.Concat(env, a, b)
	case ast.OpAdd:
		return lg.Add(env, a, b)
	case ast.OpSub:
		return lg.Sub(env, a, b)
	case ast.OpMul:
		return lg.Mul(env, a, b)
	case ast.OpDiv:
		return lg.Div(env, a, b)
	case ast.OpIDiv:
		return lg.IDiv(env, a, b)
	case ast.OpMod:
		return lg.Mod(env, a, b)
	case ast.OpPow:
		return lg.Pow(env, a, b)
	}
	lg.Errorf("unsupported binary operator")
	return lg.Nil
}
