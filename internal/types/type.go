// Package types implements lug's gradual type system: optional annotations,
// type aliases with generics, unions and singletons, and a checker that only
// constrains what annotations constrain. Unannotated code flows as any, so
// existing Lua programs check without errors.
//
// The package is analysis only: it depends on the parser's AST, never
// evaluates anything, and has no effect on interpretation.
package types

import "fmt"

// maxSubstDepth bounds alias expansion. A recursive alias whose inner
// reference stays identical closes on itself; one that grows its arguments
// at every level (type A<T> = { x: A<{T}> }) would otherwise expand forever.
const maxSubstDepth = 64

// Kind identifies what a Type holds.
type Kind int

const (
	KNil Kind = iota
	KNumber
	KString
	KBoolean
	KThread
	KTable
	KFunction
	KUnion
	KInter
	KStrSingleton  // a string literal type: "get"
	KBoolSingleton // true or false
	KAny
	KUnknown
	KNever
	KError    // error recovery: compatible with everything, silent
	KRef      // a named alias reference, resolved on demand
	KGeneric  // a quantified type variable: T in <T>(T) -> T
	KVariadic // a type pack: ...number, or a generic pack a... (Elem nil)
	KPackLit  // an explicit pack (number, string), from a pack default
)

// Type is one type in the checker's world. Types are immutable once built:
// the checker never mutates a Type it did not create, so builtin signatures
// and alias bodies are shared across checks.
type Type struct {
	Kind Kind

	// KStrSingleton / KBoolSingleton payloads.
	Str  string
	Bool bool

	// KUnion / KInter parts; KVariadic's element type (...T).
	Parts []*Type
	Elem  *Type

	// KTable fields, in declaration order. Sealed tables come from
	// annotations: reads and writes of unknown fields are errors. Tables
	// built from constructors stay unsealed and grow silently, as in Lua.
	Props   []*Prop
	Indexer *Indexer
	Sealed  bool

	// KFunction signature.
	Fn *Func

	// KRef: an alias invocation, resolved on demand.
	Ref *Ref

	// KGeneric type variable name; for KVariadic, the generic pack name.
	Generic string

	// KPackLit elements.
	Elems []*Type
}

// Prop is one named field of a table type.
type Prop struct {
	Name string
	Type *Type
}

// Indexer is one [K]: V mapping of a table type.
type Indexer struct {
	Key *Type
	Val *Type
}

// Param is one parameter of a function signature.
type Param struct {
	Name string
	Type *Type
}

// Func is a function signature: fixed parameters, an optional variadic tail,
// fixed returns with an optional variadic tail. Generics are the names
// quantified by the signature: type params first, then pack params.
type Func struct {
	Generics     []string
	PackGenerics []string
	Params       []Param
	Vararg       *Type // a pack, or nil for fixed arity
	Rets         []*Type
	RetTail      *Type // a pack, or nil for no variadic return
	HasSelf      bool  // method-style signature: self is Params[0]
}

// Ref is a lazy reference to a type alias. Resolution happens on demand so
// recursive aliases (type Tree = { children: {Tree} }) work without a
// separate forwarding pass: the reference inside the body stays a reference.
type Ref struct {
	Name  string
	Alias *Alias
	Args  []*Type // already-resolved type arguments
}

// Alias is one declared type alias. Body is resolved once, with each
// parameter appearing as a KGeneric type (or a KVariadic generic pack).
type Alias struct {
	Name     string
	Params   []string // type parameter names, pack params last
	IsPack   []bool   // parallel to Params: the parameter is a pack
	Defaults []*Type  // per-parameter default, or nil
	Body     *Type
}

// ---------------------------------------------------------------------------
// Constructors for the primitive and special types.
// ---------------------------------------------------------------------------

var (
	Nil     = &Type{Kind: KNil}
	Number  = &Type{Kind: KNumber}
	String  = &Type{Kind: KString}
	Boolean = &Type{Kind: KBoolean}
	Thread  = &Type{Kind: KThread}
	Any     = &Type{Kind: KAny}
	Unknown = &Type{Kind: KUnknown}
	Never   = &Type{Kind: KNever}
	ErrType = &Type{Kind: KError}
	Table   = &Type{Kind: KTable} // the untyped table: any key, any value
	// AnyFunc accepts anything and returns anything: the untyped function.
	AnyFunc = &Type{Kind: KFunction, Fn: &Func{Vararg: Variadic(Any), RetTail: Variadic(Any)}}
)

func Str(v string) *Type { return &Type{Kind: KStrSingleton, Str: v} }

func Bool(v bool) *Type { return &Type{Kind: KBoolSingleton, Bool: v} }

// Union builds a union, splicing nested unions so expectations like
// number | (string | nil) look flat to every consumer.
func Union(parts ...*Type) *Type {
	return &Type{Kind: KUnion, Parts: splice(KUnion, parts)}
}

// Inter builds an intersection, splicing nested intersections.
func Inter(parts ...*Type) *Type {
	return &Type{Kind: KInter, Parts: splice(KInter, parts)}
}

func splice(kind Kind, parts []*Type) []*Type {
	var out []*Type
	for _, p := range parts {
		if p == nil {
			continue
		}
		if p.Kind == kind {
			out = append(out, splice(kind, p.Parts)...)
			continue
		}
		out = append(out, p)
	}
	return out
}

func Generic(name string) *Type { return &Type{Kind: KGeneric, Generic: name} }

func GenericPack(name string) *Type { return &Type{Kind: KVariadic, Generic: name} }

func Variadic(elem *Type) *Type { return &Type{Kind: KVariadic, Elem: elem} }

// Optional returns T with nil accepted: T?.
func Optional(t *Type) *Type { return Union(t, Nil) }

// FuncOf builds a function type.
func FuncOf(params []Param, rets []*Type) *Type {
	return &Type{Kind: KFunction, Fn: &Func{Params: params, Rets: rets}}
}

// TableOf builds a table type from props.
func TableOf(props ...*Prop) *Type { return &Type{Kind: KTable, Props: props} }

// ArrayOf builds the {T} array shape: an indexer keyed by number.
func ArrayOf(elem *Type) *Type {
	return &Type{Kind: KTable, Indexer: &Indexer{Key: Number, Val: elem}}
}

// IsAny reports whether t accepts every value silently: any, unknown and
// error recoveries, the gradual escape hatches.
func IsAny(t *Type) bool {
	switch t.Kind {
	case KAny, KUnknown, KError:
		return true
	}
	return false
}

// IsNilable reports whether nil may flow into t.
func IsNilable(t *Type) bool {
	t = t.Deref()
	switch t.Kind {
	case KNil, KAny, KUnknown, KNever, KError:
		return true
	case KUnion:
		for _, p := range t.Parts {
			if IsNilable(p) {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Alias resolution and substitution.
// ---------------------------------------------------------------------------

// Deref resolves alias references down to a concrete shape. A reference that
// closes on a recursive alias resolves one level and hands back the body;
// the inner reference is left lazy, so dereferencing never loops.
func (t *Type) Deref() *Type {
	t, _ = subst(t, nil, nil, nil, 0, nil)
	return t
}

// DerefRecursive is Deref, also reporting whether a recursive alias closed
// on itself during resolution: the type reached itself.
func (t *Type) DerefRecursive() (*Type, bool) { return subst(t, nil, nil, nil, 0, nil) }

// refKey identifies an alias invocation on the current resolution path, so
// alternating cycles (type A = {b: B} type B = {a: A}) close like direct
// ones do.
func refKey(r *Ref) string {
	key := r.Name
	for _, arg := range r.Args {
		key += fmt.Sprintf("|%p", arg)
	}
	return key
}

// subst walks t applying the alias's type arguments, reporting whether a
// lazy recursive reference survived (the type is cyclic). skip names
// generics that must stay quantified (a nested function's own parameters).
func subst(t *Type, bind *Alias, args []*Type, skip map[string]bool, depth int, seen map[string]bool) (*Type, bool) {
	if seen == nil {
		seen = make(map[string]bool, 4)
	}
	if t == nil {
		return Any, false
	}
	if depth > maxSubstDepth {
		return Any, false
	}
	switch t.Kind {
	case KGeneric:
		if skip[t.Generic] {
			return t, false
		}
		if bind != nil {
			for i, name := range bind.Params {
				if name == t.Generic {
					if arg := pickArg(bind, args, i); arg != nil {
						return arg, false
					}
					return Any, false
				}
			}
		}
		return t, false
	case KVariadic:
		if t.Generic != "" && !skip[t.Generic] && bind != nil {
			for i, name := range bind.Params {
				if bind.IsPack[i] && name == t.Generic {
					if arg := pickArg(bind, args, i); arg != nil {
						return arg, false
					}
					return Any, false
				}
			}
			return t, false
		}
		if t.Elem == nil {
			return t, false // a generic pack reference
		}
		elem, lazy := subst(t.Elem, bind, args, skip, depth+1, seen)
		return &Type{Kind: KVariadic, Elem: elem}, lazy
	case KPackLit:
		out := &Type{Kind: KPackLit, Elems: make([]*Type, len(t.Elems))}
		lazy := false
		for i, e := range t.Elems {
			et, lazy2 := subst(e, bind, args, skip, depth+1, seen)
			out.Elems[i] = et
			lazy = lazy || lazy2
		}
		return out, lazy
	case KUnion, KInter:
		out := &Type{Kind: t.Kind, Parts: make([]*Type, len(t.Parts))}
		lazy := false
		for i, p := range t.Parts {
			pt, lazy2 := subst(p, bind, args, skip, depth+1, seen)
			out.Parts[i] = pt
			lazy = lazy || lazy2
		}
		return out, lazy
	case KTable:
		out := &Type{Kind: KTable, Sealed: t.Sealed}
		lazy := false
		if t.Props != nil {
			out.Props = make([]*Prop, len(t.Props))
			for i, p := range t.Props {
				pt, lazy2 := subst(p.Type, bind, args, skip, depth+1, seen)
				out.Props[i] = &Prop{Name: p.Name, Type: pt}
				lazy = lazy || lazy2
			}
		}
		if t.Indexer != nil {
			key, lk := subst(t.Indexer.Key, bind, args, skip, depth+1, seen)
			val, lv := subst(t.Indexer.Val, bind, args, skip, depth+1, seen)
			out.Indexer = &Indexer{Key: key, Val: val}
			lazy = lazy || lk || lv
		}
		return out, lazy
	case KFunction:
		if t.Fn == nil {
			return t, false
		}
		fn := *t.Fn
		if bind == nil {
			return t, false // nothing to substitute
		}
		// A nested function's own generics shadow the alias's parameters.
		if len(fn.Generics)+len(fn.PackGenerics) > 0 {
			skip = shadowed(skip, fn.Generics, fn.PackGenerics)
		}
		params := make([]Param, len(fn.Params))
		lazy := false
		for i, p := range fn.Params {
			pt, l := subst(p.Type, bind, args, skip, depth+1, seen)
			params[i] = Param{Name: p.Name, Type: pt}
			lazy = lazy || l
		}
		rets := make([]*Type, len(fn.Rets))
		for i, r := range fn.Rets {
			rt, l := subst(r, bind, args, skip, depth+1, seen)
			rets[i] = rt
			lazy = lazy || l
		}
		vt, vl := substP(fn.Vararg, bind, args, skip, depth+1, seen)
		tt, tl := substP(fn.RetTail, bind, args, skip, depth+1, seen)
		return &Type{Kind: KFunction, Fn: &Func{
			Generics: fn.Generics, PackGenerics: fn.PackGenerics,
			Params: params, Vararg: vt,
			Rets: rets, RetTail: tt, HasSelf: fn.HasSelf,
		}}, lazy || vl || tl
	case KRef:
		if t.Ref == nil || t.Ref.Alias == nil || t.Ref.Alias.Body == nil {
			return Any, false
		}
		// The same alias invoked with the same arguments closes the cycle:
		// keep the reference lazy instead of descending.
		if bind == t.Ref.Alias && sameArgs(bind, args, t.Ref.Args) {
			return t, true
		}
		// a repeat anywhere on the path closes an alternating cycle
		// (type A = {b: B} type B = {a: A}) the same way
		key := refKey(t.Ref)
		if seen[key] {
			return t, true
		}
		seen[key] = true
		defer delete(seen, key)
		return subst(t.Ref.Alias.Body, t.Ref.Alias, t.Ref.Args, nil, depth+1, seen)
	}
	return t, false
}

// substP substitutes inside an optional pack slot.
func substP(t *Type, bind *Alias, args []*Type, skip map[string]bool, depth int, seen map[string]bool) (*Type, bool) {
	if t == nil {
		return nil, false
	}
	return subst(t, bind, args, skip, depth, seen)
}

// shadowed copies skip with a nested signature's generic names added.
func shadowed(skip map[string]bool, names ...[]string) map[string]bool {
	out := make(map[string]bool, len(skip)+4)
	for k := range skip {
		out[k] = true
	}
	for _, group := range names {
		for _, n := range group {
			out[n] = true
		}
	}
	return out
}

// pickArg returns the type argument for parameter i: the explicit argument,
// or the alias's declared default.
func pickArg(bind *Alias, args []*Type, i int) *Type {
	if i < len(args) && args[i] != nil {
		return args[i]
	}
	if i < len(bind.Defaults) && bind.Defaults[i] != nil {
		return bind.Defaults[i]
	}
	return nil
}

// sameArgs reports whether two argument lists pick the same types, which is
// the case when a recursive alias repeats verbatim.
func sameArgs(bind *Alias, a, b []*Type) bool {
	n := len(bind.Params)
	for _, l := range [2][]*Type{a, b} {
		if len(l) > n {
			n = len(l)
		}
	}
	for i := 0; i < n; i++ {
		if pickArg(bind, a, i) != pickArg(bind, b, i) {
			return false
		}
	}
	return true
}
