package types

// The checker walks the AST once, mirroring the interpreter's scopes. It is
// gradual where Lua is dynamic, but initialized primitive locals retain their
// inferred number, string, or boolean type. Dynamic idioms (unknown globals,
// tables with metamethods, and any-valued calls) remain unchecked.

import (
	"fmt"

	"github.com/pulseaiclub/lug/internal/ast"
)

// Error is one type error, positioned at the statement or expression line.
type Error struct {
	Line int
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("%d: %s", e.Line, e.Msg) }

// maxErrors stops runaway cascades: one early mismatch must not drown the
// output in follow-up noise.
const maxErrors = 200

// Binding holds the declared or inferred constraint and the current read type.
type Binding struct {
	Declared *Type
	Cur      *Type
}

// Scope holds the locals visible in one block.
type Scope struct {
	parent *Scope
	vars   map[string]*Binding
}

func (s *Scope) lookup(name string) *Binding {
	for sc := s; sc != nil; sc = sc.parent {
		if b, ok := sc.vars[name]; ok {
			return b
		}
	}
	return nil
}

// TypeScope holds the type aliases and in-scope generic names of one block.
type TypeScope struct {
	parent   *TypeScope
	aliases  map[string]*Alias
	generic  map[string]bool // type parameters in scope
	genPacks map[string]bool // type-pack parameters in scope
}

func (s *TypeScope) lookup(name string) *Alias {
	for ts := s; ts != nil; ts = ts.parent {
		if a, ok := ts.aliases[name]; ok {
			return a
		}
	}
	return nil
}

func (s *TypeScope) isGeneric(name string) bool {
	for ts := s; ts != nil; ts = ts.parent {
		if ts.generic[name] {
			return true
		}
	}
	return false
}

func (s *TypeScope) isGenericPack(name string) bool {
	for ts := s; ts != nil; ts = ts.parent {
		if ts.genPacks[name] {
			return true
		}
	}
	return false
}

// fnCtx tracks the function being checked. rets is the declared return list,
// nil while inferring from return statements; collected gathers those
// returns. vararg is the type of `...` in the body.
type fnCtx struct {
	parent        *fnCtx
	rets          []*Type
	retTail       *Type
	vararg        *Type
	collected     []*Type // one entry per return position seen while inferring
	collectedTail *Type   // element type of an inferred variadic return
	sawReturn     bool
}

// inferredValue is one value in a Lua expression list. expr is the source
// expression, including when the value came from an expanded call.
type inferredValue struct {
	typ  *Type
	expr ast.Expr
}

// inferredPack contains the finite values of a multi-value expression and an
// optional unbounded tail. tail is the element type, not a KVariadic wrapper.
type inferredPack struct {
	values []inferredValue
	tail   *Type
	expr   ast.Expr
}

// Checker checks one parsed file.
type Checker struct {
	errs      []Error
	comparing map[[2]*Type]bool // active recursive alias comparisons
	script    map[string]*Type  // globals the script declared itself
	scope     *Scope
	tscope    *TypeScope
	refs      map[string]*Type // interned alias references
	fn        *fnCtx
	// single-walk caches: a constructor's field types and a function
	// literal's signature are computed once, so a bidirectional check
	// against an expectation never re-walks (and double-reports) them
	fieldTypes  map[ast.Expr]*Type
	funcSigs    map[*ast.FuncExpr]*Type
	exprTypes   map[ast.Expr]*Type
	annotations map[ast.Type]*Type
	locals      map[*ast.LocalStmt][]*Type
}

// Info is the result of semantic analysis. ExprTypes contains the inferred
// type for every expression visited by the checker. Annotations records
// resolved types for non-nil annotations.
type Info struct {
	Errors      []Error
	ExprTypes   map[ast.Expr]*Type
	Annotations map[ast.Type]*Type
	Locals      map[*ast.LocalStmt][]*Type // fixed constraints, including expanded values
}

// Analyze type-checks a parsed file and preserves inferred expression types.
func Analyze(file *ast.File, _ string) *Info {
	c := &Checker{
		script:      make(map[string]*Type, 8),
		scope:       newScope(nil),
		tscope:      newTypeScope(nil),
		exprTypes:   make(map[ast.Expr]*Type),
		annotations: make(map[ast.Type]*Type),
		locals:      make(map[*ast.LocalStmt][]*Type),
	}
	c.stmts(file.Stmts)
	return &Info{Errors: c.errs, ExprTypes: c.exprTypes, Annotations: c.annotations, Locals: c.locals}
}

// Check type-checks a parsed file and returns its errors, in source order.
// name labels the chunk in messages.
func Check(file *ast.File, name string) []Error {
	return Analyze(file, name).Errors
}

func (c *Checker) errorf(line int, format string, args ...any) {
	if len(c.errs) >= maxErrors {
		return
	}
	c.errs = append(c.errs, Error{Line: line, Msg: fmt.Sprintf(format, args...)})
}

func newScope(parent *Scope) *Scope {
	return &Scope{parent: parent, vars: make(map[string]*Binding, 4)}
}

func newTypeScope(parent *TypeScope) *TypeScope {
	return &TypeScope{parent: parent, aliases: make(map[string]*Alias, 4),
		generic: make(map[string]bool, 2), genPacks: make(map[string]bool, 2)}
}

// exprLine reports an expression's line; the AST stores positions as fields.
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
	case *ast.VarargExpr:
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
	}
	return 0
}

// ---------------------------------------------------------------------------
// Type resolution: annotations -> types.
// ---------------------------------------------------------------------------

// resolve converts one annotation to a type, resolving names through the
// generic frame, the alias scopes and the primitives.
func (c *Checker) resolve(t ast.Type) *Type {
	if t == nil {
		return Any
	}
	resolved := c.resolveType(t)
	if c.annotations != nil {
		c.annotations[t] = resolved
	}
	return resolved
}

func (c *Checker) resolveType(t ast.Type) *Type {
	switch x := t.(type) {
	case *ast.TypeNil:
		return Nil
	case *ast.TypeBool:
		return Bool(x.Val)
	case *ast.TypeStr:
		return Str(x.Val)
	case *ast.TypeOf:
		return c.infer(x.Expr)
	case *ast.TypeRef:
		return c.resolveRef(x)
	case *ast.TypeTable:
		out := &Type{Kind: KTable, Sealed: true}
		for _, p := range x.Props {
			out.Props = append(out.Props, &Prop{Name: p.Name, Type: c.resolve(p.Type)})
		}
		if x.Indexer != nil {
			out.Indexer = &Indexer{Key: c.resolve(x.Indexer.Key), Val: c.resolve(x.Indexer.Val)}
		}
		return out
	case *ast.TypeFunc:
		return c.resolveFuncType(x)
	case *ast.TypeUnion:
		return c.resolveComposite(KUnion, x.Parts)
	case *ast.TypeInter:
		return c.resolveComposite(KInter, x.Parts)
	case *ast.TypeVariadic:
		if ref, ok := x.Type.(*ast.TypeRef); ok && ref.Pack {
			return c.resolveRef(ref)
		}
		return Variadic(c.resolve(x.Type))
	case *ast.TypePackLit:
		out := &Type{Kind: KPackLit}
		for _, e := range x.Elems {
			out.Elems = append(out.Elems, c.resolve(e))
		}
		return out
	}
	return Any
}

// resolveRef resolves a named reference: a generic in frame, a primitive, or
// an alias in scope. Unknown names become the error type, which accepts
// everything silently so one bad name does not cascade.
func (c *Checker) resolveRef(x *ast.TypeRef) *Type {
	if x.Prefix == "" {
		if x.Pack && c.tscope.isGenericPack(x.Name) {
			return GenericPack(x.Name)
		}
		if !x.Pack && c.tscope.isGeneric(x.Name) {
			return Generic(x.Name)
		}
		if a := c.tscope.lookup(x.Name); a != nil {
			return c.refFor(a, x)
		}
		if !x.Pack {
			switch x.Name {
			case "nil":
				return Nil
			case "number":
				return Number
			case "string":
				return String
			case "boolean":
				return Boolean
			case "thread":
				return Thread
			case "any":
				return Any
			case "unknown":
				return Unknown
			case "never":
				return Never
			}
		}
	}
	if x.Pack {
		c.errorf(x.Line, "unknown type pack '%s'", x.Name)
	} else {
		display := x.Name
		if x.Prefix != "" {
			display = x.Prefix + "." + x.Name
		}
		c.errorf(x.Line, "unknown type '%s'", display)
	}
	return ErrType
}

// refFor builds the (interned) reference to an alias with type arguments,
// checking the argument count and shapes against the alias's parameters.
func (c *Checker) refFor(a *Alias, x *ast.TypeRef) *Type {
	var args []*Type
	for _, arg := range x.Args {
		args = append(args, c.resolve(arg))
	}
	if len(args) > len(a.Params) {
		c.errorf(x.Line, "too many type arguments for '%s': expected at most %d, got %d", a.Name, len(a.Params), len(args))
		args = args[:len(a.Params)]
	}
	// an argument that mentions the alias itself makes it grow at every
	// level; no value can ever satisfy that
	for _, arg := range args {
		if mentionsAlias(arg, a, 0) {
			c.errorf(x.Line, "type '%s' expands without bound: its argument references itself", a.Name)
			return Any
		}
	}
	for i, arg := range args {
		if argIsPack(arg) != a.IsPack[i] {
			if a.IsPack[i] {
				c.errorf(x.Line, "type argument %d for '%s' must be a type pack", i+1, a.Name)
			} else {
				c.errorf(x.Line, "type argument %d for '%s' must be a type, not a type pack", i+1, a.Name)
			}
			args[i] = Any
		}
	}
	for i := len(args); i < len(a.Params); i++ {
		if i < len(a.Defaults) && a.Defaults[i] != nil {
			args = append(args, a.Defaults[i])
			continue
		}
		c.errorf(x.Line, "type '%s' expects a type argument for '%s'", a.Name, a.Params[i])
		break
	}
	return c.internRef(a, args)
}

func argIsPack(t *Type) bool {
	k := t.Deref().Kind
	return k == KVariadic || k == KPackLit
}

// mentionsAlias reports whether t references alias a, up to a small depth:
// enough to catch self-referential arguments, shallow enough to stay cheap.
func mentionsAlias(t *Type, a *Alias, depth int) bool {
	if t == nil || depth > 16 {
		return false
	}
	switch t.Kind {
	case KRef:
		if t.Ref == nil || t.Ref.Alias == nil {
			return false
		}
		if t.Ref.Alias == a {
			return true
		}
		return mentionsAlias(t.Ref.Alias.Body, a, depth+1)
	case KVariadic:
		return mentionsAlias(t.Elem, a, depth+1)
	case KPackLit:
		for _, e := range t.Elems {
			if mentionsAlias(e, a, depth+1) {
				return true
			}
		}
	case KUnion, KInter:
		for _, p := range t.Parts {
			if mentionsAlias(p, a, depth+1) {
				return true
			}
		}
	case KTable:
		for _, p := range t.Props {
			if mentionsAlias(p.Type, a, depth+1) {
				return true
			}
		}
		if t.Indexer != nil &&
			(mentionsAlias(t.Indexer.Key, a, depth+1) || mentionsAlias(t.Indexer.Val, a, depth+1)) {
			return true
		}
	case KFunction:
		if t.Fn == nil {
			return false
		}
		for _, p := range t.Fn.Params {
			if mentionsAlias(p.Type, a, depth+1) {
				return true
			}
		}
		if mentionsAlias(t.Fn.Vararg, a, depth+1) {
			return true
		}
		for _, r := range t.Fn.Rets {
			if mentionsAlias(r, a, depth+1) {
				return true
			}
		}
		if mentionsAlias(t.Fn.RetTail, a, depth+1) {
			return true
		}
	}
	return false
}

// internRef reuses one KRef node per (alias identity, argument shapes) pair,
// so recursive alias bodies close on the same reference instead of
// expanding. The key uses the alias's identity, not its name: two aliases
// may shadow each other's name across scopes.
func (c *Checker) internRef(a *Alias, args []*Type) *Type {
	key := fmt.Sprintf("%p", a)
	for _, arg := range args {
		key += "\x00" + arg.String()
	}
	if r, ok := c.refs[key]; ok {
		return r
	}
	t := &Type{Kind: KRef, Ref: &Ref{Name: a.Name, Alias: a, Args: args}}
	if c.refs == nil {
		c.refs = make(map[string]*Type)
	}
	c.refs[key] = t
	return t
}

// resolveComposite resolves a union or intersection, flattening nested
// composites of the same kind.
func (c *Checker) resolveComposite(kind Kind, parts []ast.Type) *Type {
	out := &Type{Kind: kind}
	var flatten func(ast.Type)
	flatten = func(t ast.Type) {
		if u, ok := t.(*ast.TypeUnion); ok && kind == KUnion {
			for _, p := range u.Parts {
				flatten(p)
			}
			return
		}
		if u, ok := t.(*ast.TypeInter); ok && kind == KInter {
			for _, p := range u.Parts {
				flatten(p)
			}
			return
		}
		out.Parts = append(out.Parts, c.resolve(t))
	}
	for _, p := range parts {
		flatten(p)
	}
	return out
}

// resolveFuncType resolves a function annotation, declaring its generics for
// the duration of its parameter and return types.
func (c *Checker) resolveFuncType(x *ast.TypeFunc) *Type {
	ts := newTypeScope(c.tscope)
	fn := &Func{}
	for _, g := range x.Generics {
		if g.Pack {
			if ts.genPacks[g.Name] {
				c.errorf(x.Line, "generic pack '%s' is already declared", g.Name)
			}
			ts.genPacks[g.Name] = true
			fn.PackGenerics = append(fn.PackGenerics, g.Name)
		} else {
			if ts.generic[g.Name] {
				c.errorf(x.Line, "generic '%s' is already declared", g.Name)
			}
			ts.generic[g.Name] = true
			fn.Generics = append(fn.Generics, g.Name)
		}
	}
	outer := c.tscope
	c.tscope = ts
	for _, p := range x.Params {
		fn.Params = append(fn.Params, Param{Name: p.Name, Type: c.resolve(p.Type)})
	}
	if x.Vararg != nil {
		fn.Vararg = c.resolve(x.Vararg)
	}
	for _, r := range x.Rets {
		fn.Rets = append(fn.Rets, c.resolve(r))
	}
	if x.RetVararg != nil {
		fn.RetTail = c.resolve(x.RetVararg)
	}
	c.tscope = outer
	return &Type{Kind: KFunction, Fn: fn}
}

// declareAlias registers a `type Name = ...` header: the name and its
// parameters exist before any body resolves, so recursive and mutual
// references resolve lazily to the same alias.
func (c *Checker) declareAlias(s *ast.TypeAliasStmt) {
	if _, exists := c.tscope.aliases[s.Name]; exists {
		c.errorf(s.Line, "type '%s' is already defined", s.Name)
		return
	}
	a := &Alias{Name: s.Name}
	for _, p := range s.Params {
		a.Params = append(a.Params, p.Name)
		a.IsPack = append(a.IsPack, p.Pack)
	}
	c.tscope.aliases[s.Name] = a
}

// resolveAlias resolves an already-registered alias's defaults and body,
// with the alias's own parameters in scope.
func (c *Checker) resolveAlias(s *ast.TypeAliasStmt) {
	a := c.tscope.lookup(s.Name)
	if a == nil {
		return // the header failed; the error is already reported
	}
	ts := newTypeScope(c.tscope)
	for _, p := range s.Params {
		if p.Pack {
			ts.genPacks[p.Name] = true
		} else {
			ts.generic[p.Name] = true
		}
	}
	outer := c.tscope
	c.tscope = ts
	for _, p := range s.Params {
		if p.Default == nil {
			a.Defaults = append(a.Defaults, nil)
			continue
		}
		def := c.resolve(p.Default)
		// a default that mentions the alias itself never resolves
		if mentionsAlias(def, a, 0) {
			c.errorf(s.Line, "default for '%s' is cyclic", p.Name)
			a.Defaults = append(a.Defaults, Any)
			continue
		}
		switch {
		case !p.Pack && argIsPack(def):
			c.errorf(s.Line, "default for '%s' must be a type, not a type pack", p.Name)
			def = Any
		case p.Pack && def.Kind != KVariadic && def.Kind != KPackLit:
			c.errorf(s.Line, "default for '%s...' must be a type pack", p.Name)
			def = Variadic(Any)
		case p.Pack && def.Kind == KPackLit:
			// a parenthesized pack default stands as written
		}
		a.Defaults = append(a.Defaults, def)
	}
	a.Body = c.resolve(s.Rhs)
	c.tscope = outer
	if unguardedCycle(a.Body, a, make(map[*Alias]bool)) {
		c.errorf(s.Line, "cyclic type '%s' needs a table or function boundary", a.Name)
		a.Body = ErrType
		return
	}
	// a body that re-invokes the alias with different arguments grows at
	// every level (type A<T> = {x: A<{T}>}); no value can satisfy it
	if a.Body != nil && !invokesIdentically(a) {
		c.errorf(s.Line, "type '%s' expands without bound: it re-invokes itself with different arguments", a.Name)
		a.Body = nil
	}
}

// A = A | number cannot be unfolded by union checking. In contrast a
// record like Node = {next: Node?} only unfolds when a field is visited.
func unguardedCycle(t *Type, root *Alias, seen map[*Alias]bool) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case KRef:
		a := t.Ref.Alias
		if a == root {
			return true
		}
		if a != nil && !seen[a] {
			seen[a] = true
			return unguardedCycle(a.Body, root, seen)
		}
	case KUnion, KInter:
		for _, part := range t.Parts {
			if unguardedCycle(part, root, seen) {
				return true
			}
		}
	}
	return false
}

// invokesIdentically reports whether every self-reference in the alias body
// passes the parameters through unchanged, which closes the recursion.
func invokesIdentically(a *Alias) bool {
	return !bodyGrows(a.Body, a, 0)
}

func bodyGrows(t *Type, a *Alias, depth int) bool {
	if t == nil || depth > 32 {
		return false
	}
	switch t.Kind {
	case KRef:
		if t.Ref == nil || t.Ref.Alias != a {
			return false
		}
		if len(t.Ref.Args) != len(a.Params) {
			return true
		}
		for i, arg := range t.Ref.Args {
			if !passesThrough(arg, a.Params[i]) {
				return true
			}
		}
		return false
	case KVariadic:
		return bodyGrows(t.Elem, a, depth+1)
	case KPackLit:
		for _, e := range t.Elems {
			if bodyGrows(e, a, depth+1) {
				return true
			}
		}
	case KUnion, KInter:
		for _, p := range t.Parts {
			if bodyGrows(p, a, depth+1) {
				return true
			}
		}
	case KTable:
		for _, p := range t.Props {
			if bodyGrows(p.Type, a, depth+1) {
				return true
			}
		}
		if t.Indexer != nil &&
			(bodyGrows(t.Indexer.Key, a, depth+1) || bodyGrows(t.Indexer.Val, a, depth+1)) {
			return true
		}
	case KFunction:
		if t.Fn == nil {
			return false
		}
		for _, p := range t.Fn.Params {
			if bodyGrows(p.Type, a, depth+1) {
				return true
			}
		}
		if bodyGrows(t.Fn.Vararg, a, depth+1) || bodyGrows(t.Fn.RetTail, a, depth+1) {
			return true
		}
		for _, r := range t.Fn.Rets {
			if bodyGrows(r, a, depth+1) {
				return true
			}
		}
	}
	return false
}

// passesThrough reports whether arg is exactly the parameter name.
func passesThrough(t *Type, name string) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case KGeneric:
		return t.Generic == name
	case KVariadic:
		return t.Elem == nil && t.Generic == name
	}
	return false
}

// ---------------------------------------------------------------------------
// Statements.
// ---------------------------------------------------------------------------

func (c *Checker) block(b *ast.Block) {
	c.scope = newScope(c.scope)
	c.tscope = newTypeScope(c.tscope)
	defer func() {
		c.scope = c.scope.parent
		c.tscope = c.tscope.parent
	}()
	c.stmts(b.Stmts)
}

// stmts walks one block's statements. Type aliases are declared in two
// phases: every name registers first, then the bodies resolve, so aliases
// can reference each other regardless of order.
func (c *Checker) stmts(list []ast.Stmt) {
	for _, s := range list {
		if alias, ok := s.(*ast.TypeAliasStmt); ok {
			c.declareAlias(alias)
		}
	}
	for _, s := range list {
		c.stmt(s)
	}
}

func (c *Checker) stmt(s ast.Stmt) {
	switch x := s.(type) {
	case *ast.TypeAliasStmt:
		c.resolveAlias(x)
	case *ast.LocalStmt:
		c.localStmt(x)
	case *ast.LocalFuncStmt:
		c.localFunc(x)
	case *ast.FuncStmt:
		c.funcStat(x)
	case *ast.AssignStmt:
		c.assignStmt(x)
	case *ast.CallStmt:
		c.infer(x.Call)
	case *ast.DoStmt:
		c.block(x.Body)
	case *ast.WhileStmt:
		c.infer(x.Cond)
		c.block(x.Body)
	case *ast.RepeatStmt:
		// the condition sees the body's locals, as at run time
		c.scope = newScope(c.scope)
		c.tscope = newTypeScope(c.tscope)
		c.stmts(x.Body.Stmts)
		c.infer(x.Cond)
		c.scope = c.scope.parent
		c.tscope = c.tscope.parent
	case *ast.IfStmt:
		for i, cond := range x.Conds {
			c.infer(cond)
			c.block(x.Blocks[i])
		}
		if x.Else != nil {
			c.block(x.Else)
		}
	case *ast.NumForStmt:
		c.numFor(x)
	case *ast.GenForStmt:
		c.genFor(x)
	case *ast.ReturnStmt:
		c.returnStmt(x)
	case *ast.BreakStmt, *ast.GotoStmt, *ast.LabelStmt:
		// no type content
	}
}

// inferValueList types an expression list the way the run time evaluates
// it: every expression yields one value, except the last, which may expand
// to several (a call, or `...`).
func (c *Checker) inferValueList(vals []ast.Expr) inferredPack {
	var out inferredPack
	for i, v := range vals {
		if i == len(vals)-1 {
			last := c.inferMulti(v)
			out.values = append(out.values, last.values...)
			out.tail, out.expr = last.tail, last.expr
			break
		}
		out.values = append(out.values, inferredValue{typ: c.infer(v), expr: v})
	}
	return out
}

// inferMulti types an expression that may produce several values.
func (c *Checker) inferMulti(e ast.Expr) inferredPack {
	pack := inferredPack{expr: e}
	switch x := e.(type) {
	case *ast.CallExpr:
		fn := c.infer(x.Fn)
		pack = c.callOn(fn, x.Args, x.Line)
		pack.expr = e
	case *ast.MethodExpr:
		obj := c.infer(x.Obj)
		ft := c.indexType(obj, &ast.StringExpr{Line: x.Line, Val: x.Name}, x.Line)
		args := make([]ast.Expr, 0, len(x.Args)+1)
		args = append(args, x.Obj)
		args = append(args, x.Args...)
		pack = c.callOn(ft, args, x.Line)
		pack.expr = e
	case *ast.VarargExpr:
		if c.fn == nil {
			pack.tail = Any // arguments supplied to Script.Run by the host
		} else if c.fn.vararg != nil {
			pack.tail = variadicElem(c.fn.vararg)
		}
	default:
		pack.values = []inferredValue{{typ: c.infer(e), expr: e}}
	}
	if e != nil {
		if len(pack.values) > 0 {
			c.exprTypes[e] = pack.values[0].typ
		} else if pack.tail != nil {
			c.exprTypes[e] = pack.tail
		} else {
			c.exprTypes[e] = Any
		}
	}
	for i := range pack.values {
		pack.values[i].expr = e
	}
	return pack
}

func packFirst(pack inferredPack) *Type {
	if len(pack.values) > 0 {
		return pack.values[0].typ
	}
	if pack.tail != nil {
		return pack.tail
	}
	return Any
}

// localStmt checks `local a, b: T = ...`, declaring each binding.
func (c *Checker) localStmt(x *ast.LocalStmt) {
	vals := c.inferValueList(x.Vals)
	constraints := make([]*Type, len(x.Names))
	c.locals[x] = constraints
	for i, name := range x.Names {
		var declared *Type
		if i < len(x.Annos) && x.Annos[i] != nil {
			declared = c.resolve(x.Annos[i])
		}
		hasType := i < len(vals.values) || vals.tail != nil && i >= len(vals.values)
		if declared != nil {
			switch {
			case i < len(vals.values):
				v := vals.values[i]
				c.checkExprTyped(v.expr, v.typ, declared)
			case vals.tail != nil:
				c.requireAssignable(exprLine(vals.expr), vals.tail, declared, "return value")
			case i < len(x.Vals):
				// A known void call stores nil. A plain short value list
				// leaves later locals uninitialized, as in Lua.
				c.checkExprTyped(x.Vals[i], Nil, declared)
			}
		}
		cur := declared
		if declared == nil {
			switch {
			case i < len(vals.values):
				cur = vals.values[i].typ
			case vals.tail != nil:
				cur = vals.tail
			default:
				cur = Any
			}
		} else if !hasType {
			cur = Optional(declared)
		}
		if declared == nil && inferredPrimitive(cur) {
			declared = cur
		}
		constraints[i] = declared
		c.scope.vars[name] = &Binding{Declared: declared, Cur: cur}
	}
}

// localFunc checks `local function f(...)`: the binding exists before the
// body so the body can recurse.
func (c *Checker) localFunc(x *ast.LocalFuncStmt) {
	annotated := len(x.Rets) > 0 || x.RetVararg != nil || hasAnyAnno(x.ParamAnno) || x.VarargAnno != nil
	head := c.funcHead(x.Generics, x.Params, x.ParamAnno, x.Vararg, x.VarargAnno, x.Rets, x.RetVararg, false)
	sig := head
	if !annotated {
		// placeholder for the recursive references inside the body
		sig = &Type{Kind: KFunction, Fn: &Func{
			Params: head.Fn.Params, Vararg: head.Fn.Vararg,
			Rets: []*Type{Any}, HasSelf: head.Fn.HasSelf,
		}}
	}
	b := &Binding{Declared: sig, Cur: sig}
	c.scope.vars[x.Name] = b
	final := c.funcBodyOf(head, x.Body, x.Line)
	b.Cur, b.Declared = final, final
}

// funcStat checks `function M.f(...)` / `function M:m(...)`.
func (c *Checker) funcStat(x *ast.FuncStmt) {
	params, annos := x.Params, x.ParamAnno
	hasSelf := x.Method != ""
	head := c.funcHead(x.Generics, params, annos, x.Vararg, x.VarargAnno, x.Rets, x.RetVararg, hasSelf)
	final := c.funcBodyOf(head, x.Body, x.Line)
	// like at run time: `function M:f()` stores into M.f, not into M
	target := x.Target
	if x.Method != "" {
		target = &ast.IndexExpr{Line: x.Line, Obj: x.Target, Key: &ast.StringExpr{Line: x.Line, Val: x.Method}}
	}
	c.assignTo(target, nil, final, x.Line)
}

func hasAnyAnno(annos []ast.Type) bool {
	for _, a := range annos {
		if a != nil {
			return true
		}
	}
	return false
}

func (c *Checker) assignStmt(x *ast.AssignStmt) {
	vals := c.inferValueList(x.Vals)
	for i, t := range x.Targets {
		var vt *Type
		var val ast.Expr
		switch {
		case i < len(vals.values):
			vt, val = vals.values[i].typ, vals.values[i].expr
		case vals.tail != nil:
			vt, val = vals.tail, vals.expr
		default:
			vt = Nil
			if i < len(x.Vals) {
				val = x.Vals[i]
			}
		}
		c.assignTo(t, val, vt, x.Line)
	}
}

func (c *Checker) numFor(x *ast.NumForStmt) {
	for _, e := range []ast.Expr{x.Init, x.Limit, x.Step} {
		if e == nil {
			continue
		}
		vt := c.infer(e)
		if !c.assignable(vt, Number) {
			c.errorf(x.Line, "'for' bound must be a number, got '%s'", vt.String())
			continue
		}
	}

	var declared *Type
	if x.VarAnno != nil {
		declared = c.resolve(x.VarAnno)
		if !c.assignable(Number, declared) {
			c.errorf(x.Line, "numeric 'for' control variable must be a number, got '%s'", declared.String())
			declared = Number
		}
	} else {
		declared = Number
	}
	c.scope = newScope(c.scope)
	c.tscope = newTypeScope(c.tscope)
	c.scope.vars[x.Var] = &Binding{Declared: declared, Cur: declared}
	c.block(x.Body)
	c.scope = c.scope.parent
	c.tscope = c.tscope.parent
}

func (c *Checker) genFor(x *ast.GenForStmt) {
	for _, e := range x.Exprs {
		c.infer(e)
	}
	c.scope = newScope(c.scope)
	c.tscope = newTypeScope(c.tscope)
	for i, name := range x.Names {
		declared := Any
		annotated := false
		if i < len(x.Annos) && x.Annos[i] != nil {
			declared = c.resolve(x.Annos[i])
			annotated = true
		}
		c.scope.vars[name] = &Binding{Declared: boolT(annotated, declared), Cur: declared}
	}
	c.block(x.Body)
	c.scope = c.scope.parent
	c.tscope = c.tscope.parent
}

func boolT(b bool, t *Type) *Type {
	if b {
		return t
	}
	return nil
}

// returnStmt checks a return against the enclosing function's annotation, or
// feeds the inference when the function's returns are unannotated.
func (c *Checker) returnStmt(x *ast.ReturnStmt) {
	if c.fn == nil {
		for _, v := range x.Vals {
			c.infer(v)
		}
		return
	}
	c.fn.sawReturn = true
	// a trailing call expands, exactly like at run time
	vals := c.inferValueList(x.Vals)
	if c.fn.rets == nil {
		// inference: collect one type per position; the first return seen
		// at a position seeds it (no phantom nil), later ones union in.
		for i, v := range vals.values {
			if i < len(c.fn.collected) {
				c.fn.collected[i] = unionOf([]*Type{c.fn.collected[i], v.typ})
			} else {
				c.fn.collected = append(c.fn.collected, v.typ)
			}
		}
		if vals.tail != nil {
			c.fn.collectedTail = unionOf([]*Type{c.fn.collectedTail, vals.tail})
		}
		return
	}
	for i, v := range vals.values {
		var expect *Type
		if i < len(c.fn.rets) {
			expect = c.fn.rets[i]
		} else if c.fn.retTail != nil {
			expect = variadicElem(c.fn.retTail)
		}
		if expect == nil {
			continue // extra values are truncated at run time
		}
		line := exprLine(v.expr)
		if te, ok := v.expr.(*ast.TableExpr); ok {
			c.checkExprTyped(te, v.typ, expect)
			continue
		}
		c.requireAssignable(line, v.typ, expect, "return value")
	}
	start := len(vals.values)
	if vals.tail != nil {
		for i := start; i < len(c.fn.rets); i++ {
			c.requireAssignable(exprLine(vals.expr), vals.tail, c.fn.rets[i], "return value")
		}
	} else {
		for i := start; i < len(c.fn.rets); i++ {
			if !IsNilable(c.fn.rets[i]) {
				c.errorf(x.Line, "missing return value %d: expected '%s', got nil", i+1, c.fn.rets[i].String())
			}
		}
	}
	if vals.tail != nil && c.fn.retTail != nil {
		c.requireAssignable(exprLine(vals.expr), vals.tail, variadicElem(c.fn.retTail), "return value")
	}
}

// ---------------------------------------------------------------------------
// Function signatures: head (before the body) and body (the walk).
// ---------------------------------------------------------------------------

// funcHead resolves everything about a declaration except its inferred
// returns: generics, parameter annotations, vararg, and annotated returns.
func (c *Checker) funcHead(generics []ast.TypeParam, params []string, annos []ast.Type,
	vararg bool, varargAnno ast.Type, rets []ast.Type, retVararg ast.Type, hasSelf bool) *Type {

	ts := newTypeScope(c.tscope)
	fn := &Func{HasSelf: hasSelf}
	for _, g := range generics {
		if g.Pack {
			ts.genPacks[g.Name] = true
			fn.PackGenerics = append(fn.PackGenerics, g.Name)
		} else {
			ts.generic[g.Name] = true
			fn.Generics = append(fn.Generics, g.Name)
		}
	}
	outer := c.tscope
	c.tscope = ts
	for i := range params {
		var pt *Type
		if i < len(annos) && annos[i] != nil {
			pt = c.resolve(annos[i])
		} else {
			pt = Any
		}
		fn.Params = append(fn.Params, Param{Name: params[i], Type: pt})
	}
	if vararg {
		if varargAnno != nil {
			fn.Vararg = c.resolve(varargAnno)
		} else {
			fn.Vararg = Variadic(Any)
		}
	}
	var retTypes []*Type
	var retTail *Type
	for _, r := range rets {
		retTypes = append(retTypes, c.resolve(r))
	}
	if retVararg != nil {
		retTail = c.resolve(retVararg)
	}
	c.tscope = outer
	fn.Rets, fn.RetTail = retTypes, retTail
	return &Type{Kind: KFunction, Fn: fn}
}

// funcBodyOf walks a function's body under head's signature, with the
// parameters declared in the body's scope. When the returns were annotated
// they are enforced; otherwise the return statements infer them.
func (c *Checker) funcBodyOf(head *Type, body *ast.Block, line int) *Type {
	fn := head.Fn
	ctx := &fnCtx{parent: c.fn}
	if fn.Vararg != nil {
		ctx.vararg = fn.Vararg
	}
	if len(fn.Rets) > 0 || fn.RetTail != nil {
		ctx.rets = fn.Rets
		ctx.retTail = fn.RetTail
	}
	c.fn = ctx
	c.scope = newScope(c.scope)
	for _, p := range fn.Params {
		declared := p.Type
		if IsAny(p.Type) {
			declared = nil // an unannotated parameter re-types freely
		}
		c.scope.vars[p.Name] = &Binding{Declared: declared, Cur: p.Type}
	}
	c.tscope = newTypeScope(c.tscope)
	for _, name := range fn.Generics {
		c.tscope.generic[name] = true
	}
	for _, name := range fn.PackGenerics {
		c.tscope.genPacks[name] = true
	}
	c.block(body)
	c.tscope = c.tscope.parent
	c.scope = c.scope.parent
	c.fn = ctx.parent
	if ctx.rets == nil {
		// returns inferred from the body
		rets := make([]*Type, len(ctx.collected))
		copy(rets, ctx.collected)
		fn2 := *fn
		fn2.Rets = rets
		if ctx.collectedTail != nil {
			fn2.RetTail = Variadic(ctx.collectedTail)
		}
		return &Type{Kind: KFunction, Fn: &fn2}
	}
	if !ctx.sawReturn || fallsThrough(body) {
		for _, r := range ctx.rets {
			if !IsNilable(r) {
				c.errorf(line, "missing return value: expected '%s'", r.String())
				break
			}
		}
	}
	return head
}

// fallsThrough recognizes missing paths in a trailing conditional. More
// complex control flow (loops and goto) is checked at the VM return boundary.
func fallsThrough(body *ast.Block) bool {
	if body == nil || len(body.Stmts) == 0 {
		return true
	}
	switch last := body.Stmts[len(body.Stmts)-1].(type) {
	case *ast.IfStmt:
		if fallsThrough(last.Else) {
			return true
		}
		for _, branch := range last.Blocks {
			if fallsThrough(branch) {
				return true
			}
		}
	case *ast.DoStmt:
		return fallsThrough(last.Body)
	case *ast.LocalStmt, *ast.AssignStmt:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Expressions.
// ---------------------------------------------------------------------------

// infer computes and records the type of an expression.
func (c *Checker) infer(e ast.Expr) *Type {
	t := c.inferRaw(e)
	if e != nil {
		c.exprTypes[e] = t
	}
	return t
}

// inferRaw computes the type of an expression. Calls through c.infer are
// intentionally retained so nested expressions are recorded as well.
func (c *Checker) inferRaw(e ast.Expr) *Type {
	switch x := e.(type) {
	case *ast.NilExpr:
		return Nil
	case *ast.BoolExpr:
		return Boolean
	case *ast.NumberExpr:
		return Number
	case *ast.StringExpr:
		return String
	case *ast.VarargExpr:
		if c.fn != nil && c.fn.vararg != nil {
			if elem := variadicElem(c.fn.vararg); elem != nil {
				return elem
			}
		}
		return Any
	case *ast.NameExpr:
		if b := c.scope.lookup(x.Name); b != nil {
			if b.Cur != nil {
				return b.Cur
			}
			return Any
		}
		if t, ok := c.script[x.Name]; ok {
			return t
		}
		if t, ok := builtins[x.Name]; ok {
			return t
		}
		return Any // unknown globals stay gradual
	case *ast.ParenExpr:
		return c.infer(x.X)
	case *ast.IndexExpr:
		obj := c.infer(x.Obj)
		return c.indexType(obj, x.Key, x.Line)
	case *ast.CallExpr:
		fn := c.infer(x.Fn)
		return packFirst(c.callOn(fn, x.Args, x.Line))
	case *ast.MethodExpr:
		obj := c.infer(x.Obj)
		ft := c.indexType(obj, &ast.StringExpr{Line: x.Line, Val: x.Name}, x.Line)
		args := make([]ast.Expr, 0, len(x.Args)+1)
		args = append(args, x.Obj) // self
		args = append(args, x.Args...)
		return packFirst(c.callOn(ft, args, x.Line))
	case *ast.FuncExpr:
		if sig, ok := c.funcSigs[x]; ok {
			return sig
		}
		head := c.funcHead(nil, x.Params, x.ParamAnno, x.Vararg, x.VarargAnno, x.Rets, x.RetVararg, false)
		sig := c.funcBodyOf(head, x.Body, x.Line)
		if c.funcSigs == nil {
			c.funcSigs = make(map[*ast.FuncExpr]*Type)
		}
		c.funcSigs[x] = sig
		return sig
	case *ast.TableExpr:
		return c.tableType(x)
	case *ast.UnExpr:
		return c.unExpr(x)
	case *ast.BinExpr:
		return c.binExpr(x)
	}
	return Any
}

// checkExpr checks an expression against an expected type (bidirectional
// checking): literals, calls and table constructors use the expectation,
// which is where the precise errors come from.
func (c *Checker) checkExpr(e ast.Expr, expect *Type) {
	c.checkExprTyped(e, c.infer(e), expect)
}

// checkExprTyped is checkExpr with the expression's inferred type already in
// hand, so a value is never inferred twice.
func (c *Checker) checkExprTyped(e ast.Expr, vt *Type, expect *Type) {
	line := exprLine(e)
	expect = expect.Deref()
	if IsAny(expect) {
		return
	}
	switch x := e.(type) {
	case *ast.StringExpr:
		c.requireAssignable(line, c.literalStringType(x.Val, expect), expect, "string literal")
		return
	case *ast.BoolExpr:
		if expect.Kind == KBoolSingleton || (expect.Kind == KUnion && containsBoolSingleton(expect)) {
			c.requireAssignable(line, Bool(x.Val), expect, "boolean literal")
			return
		}
	case *ast.TableExpr:
		c.checkTableLiteral(x, expect)
		return
	case *ast.FuncExpr:
		// the body was walked once when the signature was inferred; the
		// expectation only judges the result
		c.requireAssignable(line, vt, expect, "function")
		return
	case *ast.CallExpr, *ast.MethodExpr:
		c.requireAssignable(line, vt, expect, "return value")
		return
	}
	c.requireAssignable(line, vt, expect, c.exprDesc(e))
}

// exprDesc names an expression kind in messages.
func (c *Checker) exprDesc(e ast.Expr) string {
	switch e.(type) {
	case *ast.NilExpr:
		return "nil"
	case *ast.StringExpr:
		return "string literal"
	case *ast.NumberExpr:
		return "number"
	case *ast.BoolExpr:
		return "boolean"
	case *ast.FuncExpr:
		return "function"
	case *ast.TableExpr:
		return "table"
	}
	return "value"
}

// literalStringType picks the singleton type of a string literal when the
// expectation is built from singletons, so `local m: "a" | "b" = "a"` checks.
func (c *Checker) literalStringType(val string, expect *Type) *Type {
	if expect.Kind == KStrSingleton {
		if expect.Str == val {
			return expect
		}
		return Str(val)
	}
	if expect.Kind == KUnion && containsStrSingleton(expect) {
		return Str(val)
	}
	return String
}

func containsStrSingleton(t *Type) bool {
	for _, p := range t.Parts {
		if p.Kind == KStrSingleton {
			return true
		}
	}
	return false
}

func containsBoolSingleton(t *Type) bool {
	for _, p := range t.Parts {
		if p.Kind == KBoolSingleton {
			return true
		}
	}
	return false
}

// requireAssignable reports a mismatch.
func (c *Checker) requireAssignable(line int, got, want *Type, what string) {
	if !c.assignable(got, want) {
		c.errorf(line, "Type '%s' is not assignable to '%s' (%s)", got.String(), want.String(), what)
	}
}

// indexType types `obj[key]`, checking the key against a known indexer and
// reporting unknown fields on sealed tables.
func (c *Checker) indexType(obj *Type, key ast.Expr, line int) *Type {
	obj = obj.Deref()
	switch obj.Kind {
	case KAny, KUnknown, KError:
		c.infer(key)
		return Any
	case KUnion:
		// Discriminated-union access (if s.circle then s.circle.r end):
		// parts that lack the key stay silent when another part supplies
		// it, and the read is the union of what the supplying parts hold.
		name, isField := key.(*ast.StringExpr)
		supplying := 0
		if isField {
			for _, p := range obj.Parts {
				if pd := p.Deref(); pd.Kind == KTable &&
					(pd.prop(name.Val) != nil || (pd.Indexer != nil && pd.Indexer.Key.Kind == KString)) {
					supplying++
				}
			}
		}
		var parts []*Type
		for _, p := range obj.Parts {
			if supplying > 0 {
				if pd := p.Deref(); pd.Kind == KTable &&
					(!isField || (pd.prop(name.Val) == nil && (pd.Indexer == nil || pd.Indexer.Key.Kind != KString))) {
					parts = append(parts, Any) // this option cannot hold the key
					continue
				}
			}
			parts = append(parts, c.indexType(p, key, line))
		}
		return unionOf(parts)
	case KNil:
		c.infer(key)
		c.errorf(line, "attempt to index a value of type 'nil'")
		return ErrType
	case KFunction:
		c.infer(key)
		c.errorf(line, "attempt to index a value of type 'function'")
		return ErrType
	case KTable:
		if s, ok := key.(*ast.StringExpr); ok {
			for _, p := range obj.Props {
				if p.Name == s.Val {
					return p.Type
				}
			}
			if obj.Indexer != nil {
				c.checkExpr(key, obj.Indexer.Key)
				return obj.Indexer.Val
			}
			if obj.Sealed {
				c.errorf(line, "Field %q is missing from '%s'", s.Val, obj.String())
				return ErrType
			}
			return Any
		}
		if obj.Indexer != nil {
			c.checkExpr(key, obj.Indexer.Key)
			return obj.Indexer.Val
		}
		kt := c.infer(key)
		if obj.Sealed && !IsAny(kt) {
			c.errorf(line, "Cannot index '%s' with '%s'", obj.String(), kt.String())
			return ErrType
		}
		return Any
	}
	c.infer(key)
	return Any
}

// callOn checks a call against a callee type and returns its multi-value pack.
func (c *Checker) callOn(ft *Type, args []ast.Expr, line int) inferredPack {
	ft = ft.Deref()
	if ft.Kind != KFunction || ft.Fn == nil {
		if ft.Kind == KUnion {
			for _, p := range ft.Parts {
				if pd := p.Deref(); pd.Kind == KFunction && pd.Fn != nil {
					return c.callOn(pd, args, line)
				}
			}
			hasNil := false
			for _, p := range ft.Parts {
				if p.Deref().Kind == KNil {
					hasNil = true
					break
				}
			}
			if !hasNil {
				c.errorf(line, "attempt to call a value of type '%s'", ft.String())
			}
		} else {
			switch ft.Kind {
			case KNil, KNumber, KString, KBoolean, KThread, KStrSingleton, KBoolSingleton:
				c.errorf(line, "attempt to call a value of type '%s'", ft.String())
			}
		}
		for _, a := range args {
			c.infer(a)
		}
		if IsAny(ft) || ft.Kind == KUnknown {
			return inferredPack{tail: Any}
		}
		return inferredPack{}
	}
	f := ft.Fn
	argPack := c.inferValueList(args)
	argTypes := make([]*Type, len(argPack.values))
	argExprs := make([]ast.Expr, len(argPack.values))
	for i, v := range argPack.values {
		argTypes[i], argExprs[i] = v.typ, v.expr
	}
	if argPack.tail != nil {
		// A variadic argument tail is compatible with the callee's tail only.
		// Fixed slots remain checked against the finite prefix.
		argTypes = append(argTypes, argPack.tail)
		argExprs = append(argExprs, argPack.expr)
	}
	var binds map[string]*Type
	if len(f.Generics)+len(f.PackGenerics) != 0 {
		binds = make(map[string]*Type)
		for i, at := range argTypes {
			if i < len(f.Params) {
				c.bindGeneric(binds, f.Params[i].Type, at)
			} else if elem := variadicElem(f.Vararg); elem != nil {
				c.bindGeneric(binds, elem, at)
			}
		}
	}
	params, vararg := f.Params, f.Vararg
	if len(binds) > 0 {
		params = make([]Param, len(f.Params))
		for i, p := range f.Params {
			params[i] = Param{Name: p.Name, Type: substGeneric(p.Type, binds)}
		}
		if f.Vararg != nil {
			vararg = substGeneric(f.Vararg, binds)
		}
	}
	for i, at := range argTypes {
		var pt *Type
		if i < len(params) {
			pt = params[i].Type
		} else if elem := variadicElem(vararg); elem != nil {
			pt = elem
		}
		if pt == nil {
			if i >= len(params) {
				c.errorf(exprLine(argExprs[i]), "expected at most %d argument%s, got %d", len(params), plural(len(params)), len(argTypes))
				break
			}
			continue
		}
		c.checkExprTyped(argExprs[i], at, pt)
	}
	for i := len(argTypes); i < len(params); i++ {
		if !IsNilable(params[i].Type) {
			c.errorf(line, "argument '%s' is missing: expected '%s', got nil", params[i].Name, params[i].Type.String())
		}
	}
	out := inferredPack{}
	for _, r := range f.Rets {
		out.values = append(out.values, inferredValue{typ: substGeneric(r, binds)})
	}
	if f.RetTail != nil {
		tail := substGeneric(f.RetTail, binds)
		tail = tail.Deref()
		if tail.Kind == KPackLit {
			for _, elem := range tail.Elems {
				out.values = append(out.values, inferredValue{typ: elem})
			}
		} else {
			out.tail = substGeneric(variadicElem(tail), binds)
		}
	}
	return out
}

// tableType infers a table constructor's type, caching each field's type so
// a later expectation-driven check never re-infers (and double-reports).
// Constructor tables stay unsealed: reads and writes of unknown fields stay
// silent, as in Lua.
func (c *Checker) tableType(x *ast.TableExpr) *Type {
	out := &Type{Kind: KTable}
	var items []*Type
	for _, f := range x.Fields {
		ft := c.infer(f.Val)
		if c.fieldTypes == nil {
			c.fieldTypes = make(map[ast.Expr]*Type)
		}
		c.fieldTypes[f.Val] = ft
		if f.Key == nil {
			items = append(items, ft)
			continue
		}
		s, ok := f.Key.(*ast.StringExpr)
		if !ok {
			c.infer(f.Key)
			continue
		}
		out.Props = append(out.Props, &Prop{Name: s.Val, Type: ft})
	}
	if len(items) > 0 {
		out.Indexer = &Indexer{Key: Number, Val: unionOf(items)}
	}
	return out
}

// fieldOf returns a constructor field's already-inferred type.
func (c *Checker) fieldOf(f ast.Field) *Type { return c.cached(f.Val) }

// cached returns an expression's remembered type from the constructor walk,
// inferring it only when it was never seen.
func (c *Checker) cached(e ast.Expr) *Type {
	if t, ok := c.fieldTypes[e]; ok {
		return t
	}
	t := c.infer(e)
	if c.fieldTypes == nil {
		c.fieldTypes = make(map[ast.Expr]*Type)
	}
	c.fieldTypes[e] = t
	return t
}

// checkTableLiteral checks a constructor against an expected table type.
// A union expectation picks whichever part fits; a recursive expectation
// (cyc) tolerates an empty constructor as the seed of a growing structure.
func (c *Checker) checkTableLiteral(x *ast.TableExpr, expect *Type) {
	expect, cyc := expect.DerefRecursive()
	if IsAny(expect) {
		return
	}
	if expect.Kind == KUnion {
		for _, p := range expect.Parts {
			if c.tableLiteralFits(x, p) {
				c.checkTableLiteralLoose(x, p, cyc)
				return
			}
		}
		c.errorf(x.Line, "Type '%s' is not assignable to '%s' (table literal)", c.infer(x).String(), expect.String())
		return
	}
	c.checkTableLiteralLoose(x, expect, cyc)
}

// tableLiteralFits reports whether the constructor could match t, so union
// expectations pick the right part before detailed checking.
func (c *Checker) tableLiteralFits(x *ast.TableExpr, t *Type) bool {
	if IsAny(t) {
		return true
	}
	t = t.Deref()
	if t.Kind != KTable {
		return false
	}
	for _, f := range x.Fields {
		s, ok := f.Key.(*ast.StringExpr)
		if !ok {
			if t.Indexer == nil {
				return false
			}
			continue
		}
		found := false
		for _, p := range t.Props {
			if p.Name == s.Val {
				found = true
				break
			}
		}
		if !found && t.Indexer == nil && t.Sealed {
			return false
		}
	}
	return true
}

// checkTableLiteralLoose checks field by field: named fields against props
// (or the indexer), array items against the indexer, and unknown fields
// against the expectation's sealedness. cyc marks a recursive expectation,
// where an empty constructor is the natural seed for a structure that
// grows later.
func (c *Checker) checkTableLiteralLoose(x *ast.TableExpr, expect *Type, cyc bool) {
	expect = expect.Deref()
	if expect.Kind != KTable {
		c.requireAssignable(x.Line, c.infer(x), expect, "table literal")
		return
	}
	var items []ast.Expr
	set := make(map[string]bool, len(x.Fields))
	for _, f := range x.Fields {
		if f.Key == nil {
			items = append(items, f.Val)
			continue
		}
		s, ok := f.Key.(*ast.StringExpr)
		if !ok {
			if expect.Indexer != nil {
				c.checkExprTyped(f.Key, c.infer(f.Key), expect.Indexer.Key)
				c.checkExprTyped(f.Val, c.fieldOf(f), expect.Indexer.Val)
			} else {
				c.infer(f.Key)
				c.cached(f.Val)
			}
			continue
		}
		set[s.Val] = true
		var pt *Type
		for _, p := range expect.Props {
			if p.Name == s.Val {
				pt = p.Type
				break
			}
		}
		if pt == nil && expect.Indexer != nil {
			c.checkExprTyped(f.Key, c.infer(f.Key), expect.Indexer.Key)
			pt = expect.Indexer.Val
		}
		if pt == nil {
			if expect.Sealed {
				c.errorf(exprLine(f.Key), "Field %q is not part of '%s'", s.Val, expect.String())
			}
			c.cached(f.Val)
			continue
		}
		c.checkExprTyped(f.Val, c.fieldOf(f), pt)
	}
	if expect.Indexer != nil {
		for _, item := range items {
			c.checkExprTyped(item, c.cached(item), expect.Indexer.Val)
		}
	} else {
		for _, item := range items {
			c.cached(item)
			if expect.Sealed {
				c.errorf(exprLine(item), "Array items are not part of '%s'", expect.String())
			}
		}
	}
	// a sealed expectation needs every non-optional field present. An empty
	// constructor at a recursive position stays legal: `{}` is how Lua
	// seeds trees that grow later, and an unsealed table may gain fields.
	if len(set) > 0 || !cyc {
		for _, p := range expect.Props {
			if !set[p.Name] && expect.Sealed && !IsNilable(p.Type) {
				c.errorf(x.Line, "Field %q is missing from '%s'", p.Name, expect.String())
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Operators.
// ---------------------------------------------------------------------------

func (c *Checker) unExpr(x *ast.UnExpr) *Type {
	vt := c.infer(x.X)
	switch x.Op {
	case ast.UnNot:
		return Boolean
	case ast.UnNeg:
		if !c.coercibleNumber(vt) {
			c.errorf(x.Line, "attempt to perform arithmetic (unary '-') on type '%s'", vt.String())
		}
		return Number
	case ast.UnLen:
		t := vt.Deref()
		bad := false
		switch t.Kind {
		case KString, KTable, KAny, KUnknown, KError, KNever:
			bad = false
		case KUnion:
			for _, p := range t.Parts {
				if !c.lengthable(p) {
					bad = true
					break
				}
			}
		default:
			bad = true
		}
		if bad {
			c.errorf(x.Line, "attempt to get length of type '%s'", vt.String())
		}
		return Number
	case ast.UnBnot:
		if !c.coercibleNumber(vt) {
			c.errorf(x.Line, "attempt to perform bitwise operation on type '%s'", vt.String())
		}
		return Number
	}
	return Any
}

func (c *Checker) lengthable(t *Type) bool {
	t = t.Deref()
	switch t.Kind {
	case KString, KTable, KAny, KUnknown, KError, KNever:
		return true
	}
	return false
}

// coercibleNumber permits numbers and dynamically resolved operands.
// Tables stay silent: they may carry an __add-family metamethod.
func (c *Checker) coercibleNumber(t *Type) bool {
	t = t.Deref()
	switch t.Kind {
	case KNumber, KTable, KAny, KUnknown, KError, KNever:
		return true
	case KUnion:
		// every option must be able to act as a number: nil in the union
		// is exactly the run time's "attempt to perform arithmetic"
		for _, p := range t.Parts {
			if !c.coercibleNumber(p) {
				return false
			}
		}
		return true
	}
	return false
}

func (c *Checker) binExpr(x *ast.BinExpr) *Type {
	switch x.Op {
	case ast.OpAnd, ast.OpOr:
		l := c.infer(x.L)
		r := c.infer(x.R)
		return unionOf([]*Type{l, r})
	}
	lt := c.infer(x.L)
	rt := c.infer(x.R)
	switch x.Op {
	case ast.OpAdd, ast.OpSub, ast.OpMul, ast.OpDiv, ast.OpIDiv, ast.OpMod, ast.OpPow:
		for _, t := range []*Type{lt, rt} {
			if !c.coercibleNumber(t) {
				c.errorf(x.Line, "attempt to perform arithmetic on type '%s'", t.String())
			}
		}
		return Number
	case ast.OpBor, ast.OpBxor, ast.OpBand, ast.OpShl, ast.OpShr:
		for _, t := range []*Type{lt, rt} {
			if !c.coercibleNumber(t) {
				c.errorf(x.Line, "attempt to perform bitwise operation on type '%s'", t.String())
			}
		}
		return Number
	case ast.OpConcat:
		for _, t := range []*Type{lt, rt} {
			if !c.concatable(t) {
				c.errorf(x.Line, "attempt to concatenate a value of type '%s'", t.String())
			}
		}
		return String
	case ast.OpLT, ast.OpLE, ast.OpGT, ast.OpGE:
		// the run time only compares numbers with numbers and strings with
		// strings (any side could still carry __lt, so unknowns stay quiet)
		lNum, rNum := c.strictNumber(lt), c.strictNumber(rt)
		lStr, rStr := c.strictString(lt), c.strictString(rt)
		switch {
		case lNum && rStr || lStr && rNum:
			c.errorf(x.Line, "attempt to compare number with string")
		case !c.comparableKind(lt) || !c.comparableKind(rt):
			c.errorf(x.Line, "attempt to compare '%s' with '%s'", lt.String(), rt.String())
		}
		return Boolean
	case ast.OpEQ, ast.OpNE:
		return Boolean
	}
	return Any
}

// concatable reports whether a value may appear in `..`: strings and numbers
// coerce; nil and booleans do not. Tables and functions stay silent: they
// may carry a __concat metamethod.
func (c *Checker) concatable(t *Type) bool {
	t = t.Deref()
	switch t.Kind {
	case KString, KNumber, KStrSingleton, KTable, KFunction, KAny, KUnknown, KError, KNever:
		return true
	case KUnion:
		// every option must be concatenable, as at run time
		for _, p := range t.Parts {
			if !c.concatable(p) {
				return false
			}
		}
		return true
	}
	return false
}

// comparableKind reports whether two values of this type may legally be
// compared with < at run time: numbers and strings can; tables may carry
// __lt, so they stay silent; nil, booleans and threads cannot be compared.
func (c *Checker) comparableKind(t *Type) bool {
	t = t.Deref()
	switch t.Kind {
	case KNil, KBoolean, KBoolSingleton, KThread:
		return false
	case KUnion:
		for _, p := range t.Parts {
			if !c.comparableKind(p) {
				return false
			}
		}
	}
	return true
}

// strictNumber reports a definitely numeric type, with no
// any in sight: only then can number-vs-string comparisons be flagged.
func (c *Checker) strictNumber(t *Type) bool {
	t = t.Deref()
	switch t.Kind {
	case KNumber:
		return true
	case KUnion:
		for _, p := range t.Parts {
			if !c.strictNumber(p) {
				return false
			}
		}
		return true
	}
	return false
}

// strictString reports a definitely-string type (singletons included).
func (c *Checker) strictString(t *Type) bool {
	t = t.Deref()
	switch t.Kind {
	case KString, KStrSingleton:
		return true
	case KUnion:
		for _, p := range t.Parts {
			if !c.strictString(p) {
				return false
			}
		}
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Assignability (gradual subtyping).
// ---------------------------------------------------------------------------

// assignable reports whether a value of type sub may flow where sup is
// expected. any flows both ways; unknown accepts everything.
func (c *Checker) assignable(sub, sup *Type) bool {
	// Compare the interned references before Deref creates fresh shapes.
	// Revisiting the same pair down a recursive field closes that path.
	if sub == sup {
		return true
	}
	if sub != nil && sup != nil && (sub.Kind == KRef || sup.Kind == KRef) {
		pair := [2]*Type{sub, sup}
		if c.comparing[pair] {
			return true
		}
		if c.comparing == nil {
			c.comparing = make(map[[2]*Type]bool)
		}
		c.comparing[pair] = true
		defer delete(c.comparing, pair)
	}
	sub, sup = sub.Deref(), sup.Deref()
	if sub == sup {
		return true
	}
	switch {
	case sub.Kind == KNever:
		return true
	case sup.Kind == KNever:
		return false
	case IsAny(sup), IsAny(sub):
		return true
	case sup.Kind == KUnknown:
		return true
	case sub.Kind == KGeneric, sup.Kind == KGeneric:
		// quantified variables compare by name; against anything concrete
		// they behave like any, since only instantiation gives them meaning
		if sub.Kind == KGeneric && sup.Kind == KGeneric {
			return sub.Generic == sup.Generic
		}
		return true
	}
	// unions: every option of sub must land somewhere in sup;
	// sub lands in (A | B) when it lands in one part
	if sub.Kind == KUnion {
		for _, p := range sub.Parts {
			if !c.assignable(p, sup) {
				return false
			}
		}
		return true
	}
	if sup.Kind == KUnion {
		for _, p := range sup.Parts {
			if c.assignable(sub, p) {
				return true
			}
		}
		return false
	}
	// intersections: any part of sub suffices; sub must satisfy every part
	if sub.Kind == KInter {
		for _, p := range sub.Parts {
			if c.assignable(p, sup) {
				return true
			}
		}
		return false
	}
	if sup.Kind == KInter {
		for _, p := range sup.Parts {
			if !c.assignable(sub, p) {
				return false
			}
		}
		return true
	}
	// singletons widen, and equal only themselves
	switch {
	case sub.Kind == KStrSingleton:
		if sup.Kind == KString {
			return true
		}
		return sup.Kind == KStrSingleton && sup.Str == sub.Str
	case sub.Kind == KBoolSingleton:
		if sup.Kind == KBoolean {
			return true
		}
		return sup.Kind == KBoolSingleton && sup.Bool == sub.Bool
	case sub.Kind == KString && sup.Kind == KStrSingleton:
		return false
	case sub.Kind == KBoolean && sup.Kind == KBoolSingleton:
		return false
	}
	// primitives
	switch sub.Kind {
	case KNil, KNumber, KString, KBoolean, KThread:
		return sub.Kind == sup.Kind
	}
	// tables: structural, covariant on fields (the read direction)
	if sub.Kind == KTable && sup.Kind == KTable {
		return c.tableAssignable(sub, sup)
	}
	// functions: parameters contravariant, returns covariant
	if sub.Kind == KFunction && sup.Kind == KFunction {
		return c.funcAssignable(sub.Fn, sup.Fn)
	}
	return false
}

func (c *Checker) tableAssignable(sub, sup *Type) bool {
	for _, p := range sup.Props {
		sp := sub.prop(p.Name)
		if sp == nil {
			if sub.Sealed {
				return false // a sealed table cannot grow the field
			}
			continue // an unsealed constructor may grow it
		}
		if !c.assignable(sp, p.Type) {
			return false
		}
	}
	if sup.Indexer != nil && sub.Indexer != nil {
		if !c.assignable(sub.Indexer.Key, sup.Indexer.Key) ||
			!c.assignable(sub.Indexer.Val, sup.Indexer.Val) {
			return false
		}
	}
	return true
}

func (t *Type) prop(name string) *Type {
	for _, p := range t.Props {
		if p.Name == name {
			return p.Type
		}
	}
	return nil
}

// funcAssignable checks a signature against another, with parameters
// contravariant and returns covariant.
func (c *Checker) funcAssignable(sub, sup *Func) bool {
	// arity: sub may not require more than sup provides
	if len(sub.Params) > len(sup.Params) && sup.Vararg == nil {
		return false
	}
	for i := range sup.Params {
		var want *Type
		if i < len(sub.Params) {
			want = sub.Params[i].Type
		} else if elem := variadicElem(sub.Vararg); elem != nil {
			want = elem
		} else {
			return false // sub takes fewer fixed params than sup passes
		}
		if !c.assignable(sup.Params[i].Type, want) {
			return false
		}
	}
	for i := len(sup.Params); i < len(sub.Params); i++ {
		// sub requires extra arguments; sup's tail must allow them
		if sup.Vararg == nil {
			return false
		}
		if elem := variadicElem(sup.Vararg); elem != nil && !c.assignable(elem, sub.Params[i].Type) {
			return false
		}
	}
	// returns, covariant
	for i := range sub.Rets {
		var want *Type
		if i < len(sup.Rets) {
			want = sup.Rets[i]
		} else if elem := variadicElem(sup.RetTail); elem != nil {
			want = elem
		} else {
			return false // sub returns more than sup promises
		}
		if !c.assignable(sub.Rets[i], want) {
			return false
		}
	}
	for i := len(sub.Rets); i < len(sup.Rets); i++ {
		if !IsNilable(sup.Rets[i]) {
			return false // sub returns fewer values than sup promises
		}
	}
	if sup.RetTail != nil {
		if sub.RetTail == nil {
			return false
		}
		se, te := variadicElem(sub.RetTail), variadicElem(sup.RetTail)
		if te != nil && se != nil && !c.assignable(se, te) {
			return false
		}
	}
	// a quantified signature instantiates to any concrete one
	return true
}

// ---------------------------------------------------------------------------
// Assignments.
// ---------------------------------------------------------------------------

// assignTo stores a value into a target, checking annotated destinations and
// re-typing unannotated ones. val is the value's own expression, nil when
// the value was synthesized (an expanded call result).
func (c *Checker) assignTo(target ast.Expr, val ast.Expr, vt *Type, line int) {
	switch x := target.(type) {
	case *ast.NameExpr:
		if b := c.scope.lookup(x.Name); b != nil {
			c.assignBinding(b, vt, line, "assignment")
			return
		}
		if declared := c.script[x.Name]; declared != nil && declared.Kind == KFunction {
			c.exprTypes[x] = declared
			c.requireAssignable(line, vt, declared, "assignment to function "+x.Name)
			return
		}
		// The host can replace globals between reads. Retain declared
		// function signatures for call checking, not transient scalar types.
		c.script[x.Name] = Any
		if vt.Kind == KFunction {
			c.script[x.Name] = vt
		}
	case *ast.IndexExpr:
		obj := c.infer(x.Obj).Deref()
		if obj.Kind == KUnion {
			field := c.indexType(obj, x.Key, line)
			c.exprTypes[x] = field
			c.checkValueInto(val, vt, field, line, "assignment to a union field")
			return
		}
		if obj.Kind == KTable {
			if s, ok := x.Key.(*ast.StringExpr); ok {
				if pt := obj.prop(s.Val); pt != nil {
					c.exprTypes[x] = pt
					c.checkValueInto(val, vt, pt, line, fmt.Sprintf("assignment to field %q", s.Val))
					return
				}
			}
			if obj.Indexer != nil {
				c.checkExpr(x.Key, obj.Indexer.Key)
				c.exprTypes[x] = obj.Indexer.Val
				c.checkValueInto(val, vt, obj.Indexer.Val, line, "assignment to an indexed value")
				return
			}
			if obj.Sealed {
				if s, ok := x.Key.(*ast.StringExpr); ok {
					c.errorf(line, "Field %q is not part of '%s'", s.Val, obj.String())
				} else {
					c.errorf(line, "Cannot add fields to '%s'", obj.String())
				}
				return
			}
			c.infer(x.Key)
			return
		}
		c.infer(x.Obj)
		c.infer(x.Key)
	default:
		c.infer(target)
	}
}

// checkValueInto checks a value against a destination type. Constructor
// values get the field-by-field check, everything else plain assignability.
func (c *Checker) checkValueInto(val ast.Expr, vt, pt *Type, line int, what string) {
	if te, ok := val.(*ast.TableExpr); ok {
		c.checkExprTyped(te, vt, pt)
		return
	}
	c.requireAssignable(line, vt, pt, what)
}

// assignBinding writes into a binding: annotated ones are checked and then
// hold their declared type (the nil from an uninitialized binding is gone);
// unannotated ones re-type.
func (c *Checker) assignBinding(b *Binding, vt *Type, line int, what string) {
	if b.Declared != nil {
		if !c.assignable(vt, b.Declared) {
			c.errorf(line, "Type '%s' is not assignable to '%s' (%s)", vt.String(), b.Declared.String(), what)
			return
		}
		b.Cur = b.Declared
		return
	}
	b.Cur = vt
}

func inferredPrimitive(t *Type) bool {
	if t == nil {
		return false
	}
	switch t.Deref().Kind {
	case KNumber, KString, KBoolean:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Small helpers.
// ---------------------------------------------------------------------------

// unionOf builds a union, collapsing to a single part when there is one and
// to any when nothing is known.
func unionOf(parts []*Type) *Type {
	var out []*Type
	for _, p := range parts {
		if p == nil {
			continue
		}
		if IsAny(p) {
			return p
		}
		if p.Kind == KUnion {
			out = append(out, p.Parts...)
			continue
		}
		out = append(out, p)
	}
	switch len(out) {
	case 0:
		return Any
	case 1:
		return out[0]
	}
	return Union(out...)
}

// variadicElem unwraps ...T (and the last element of an explicit pack).
func variadicElem(t *Type) *Type {
	if t == nil {
		return nil
	}
	t = t.Deref()
	switch t.Kind {
	case KVariadic:
		if t.Elem == nil {
			return Any // a generic pack tail
		}
		return t.Elem
	case KPackLit:
		if len(t.Elems) > 0 {
			return t.Elems[len(t.Elems)-1]
		}
	}
	return nil
}

// bindGeneric records what an argument teaches about the generic parameters
// inside a formal annotation, descending structurally: `{v: T}` against
// `{v = 1}` binds T to number. Conflicting lessons downgrade the parameter
// to any (no error), which keeps the unifier miniature: it infers, it never
// constrains.
func (c *Checker) bindGeneric(binds map[string]*Type, formal, actual *Type) {
	if formal == nil || formal == actual || IsAny(actual) {
		return
	}
	formal = formal.Deref()
	switch formal.Kind {
	case KGeneric:
		c.bindVar(binds, formal.Generic, actual)
	case KUnion:
		if ad := actual.Deref(); ad.Kind == KUnion && len(ad.Parts) == len(formal.Parts) {
			for i, fp := range formal.Parts {
				c.bindGeneric(binds, fp, ad.Parts[i])
			}
		}
	case KTable:
		if ad := actual.Deref(); ad.Kind == KTable {
			for _, fp := range formal.Props {
				if at := ad.prop(fp.Name); at != nil {
					c.bindGeneric(binds, fp.Type, at)
				}
			}
			if formal.Indexer != nil && ad.Indexer != nil {
				c.bindGeneric(binds, formal.Indexer.Val, ad.Indexer.Val)
			}
		}
	case KVariadic:
		if formal.Elem != nil {
			if ad := actual.Deref(); ad.Kind == KVariadic && ad.Elem != nil {
				c.bindGeneric(binds, formal.Elem, ad.Elem)
			}
		}
	}
}

// bindVar is bindGeneric at a single parameter: one lesson per name.
func (c *Checker) bindVar(binds map[string]*Type, name string, actual *Type) {
	if IsAny(actual) {
		return
	}
	if prev, ok := binds[name]; ok {
		if prev == actual {
			return
		}
		if c.assignable(actual, prev) {
			return // the earlier (wider or equal) lesson stands
		}
		if c.assignable(prev, actual) {
			binds[name] = actual // narrow to the more specific one
			return
		}
		binds[name] = Any
		return
	}
	binds[name] = actual
}

// substGeneric applies recorded bindings to a type.
func substGeneric(t *Type, binds map[string]*Type) *Type {
	if len(binds) == 0 || t == nil {
		return t
	}
	switch t.Kind {
	case KGeneric:
		if v, ok := binds[t.Generic]; ok {
			return v
		}
		return Any
	case KRef:
		if t.Ref == nil {
			return t
		}
		args := make([]*Type, len(t.Ref.Args))
		changed := false
		for i, arg := range t.Ref.Args {
			na := substGeneric(arg, binds)
			changed = changed || na != arg
			args[i] = na
		}
		if !changed {
			return t
		}
		return &Type{Kind: KRef, Ref: &Ref{Name: t.Ref.Name, Alias: t.Ref.Alias, Args: args}}
	case KUnion, KInter:
		out := &Type{Kind: t.Kind, Parts: make([]*Type, len(t.Parts))}
		for i, p := range t.Parts {
			out.Parts[i] = substGeneric(p, binds)
		}
		return out
	case KTable:
		out := &Type{Kind: KTable, Sealed: t.Sealed}
		for _, p := range t.Props {
			out.Props = append(out.Props, &Prop{Name: p.Name, Type: substGeneric(p.Type, binds)})
		}
		if t.Indexer != nil {
			out.Indexer = &Indexer{Key: substGeneric(t.Indexer.Key, binds), Val: substGeneric(t.Indexer.Val, binds)}
		}
		return out
	case KFunction:
		fn := t.Fn
		// a nested function's own generics shadow the outer bindings
		skip := make(map[string]bool, len(fn.Generics)+len(fn.PackGenerics))
		for _, g := range fn.Generics {
			skip[g] = true
		}
		for _, g := range fn.PackGenerics {
			skip[g] = true
		}
		params := make([]Param, len(fn.Params))
		for i, p := range fn.Params {
			params[i] = Param{Name: p.Name, Type: substG(p.Type, binds, skip)}
		}
		rets := make([]*Type, len(fn.Rets))
		for i, r := range fn.Rets {
			rets[i] = substG(r, binds, skip)
		}
		return &Type{Kind: KFunction, Fn: &Func{
			Generics: fn.Generics, PackGenerics: fn.PackGenerics,
			Params:  params,
			Vararg:  substPack(fn.Vararg, binds, skip),
			Rets:    rets,
			RetTail: substPack(fn.RetTail, binds, skip),
			HasSelf: fn.HasSelf,
		}}
	case KVariadic:
		if t.Generic != "" {
			if v, ok := binds[t.Generic]; ok {
				return v
			}
			return t
		}
		return &Type{Kind: KVariadic, Elem: substGeneric(t.Elem, binds)}
	}
	return t
}

// substG substitutes unless the type is quantified by a nested signature.
func substG(t *Type, binds map[string]*Type, skip map[string]bool) *Type {
	if quantifiedRoot(t, skip) {
		return t
	}
	return substGeneric(t, binds)
}

// substPack substitutes a pack slot, binding generic packs by name.
func substPack(t *Type, binds map[string]*Type, skip map[string]bool) *Type {
	if t == nil {
		return nil
	}
	if t.Kind == KVariadic && t.Generic != "" {
		if !skip[t.Generic] {
			if v, ok := binds[t.Generic]; ok {
				return v
			}
		}
		return t
	}
	return substG(t, binds, skip)
}

// quantifiedRoot reports whether a type is a generic that a nested
// signature quantifies, so outer bindings must not reach it.
func quantifiedRoot(t *Type, skip map[string]bool) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case KGeneric:
		return skip[t.Generic]
	case KVariadic:
		return t.Generic != "" && skip[t.Generic]
	}
	return false
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
