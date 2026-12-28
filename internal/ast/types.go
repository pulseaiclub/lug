package ast

// Type annotations are optional syntax attached to statements. They are pure
// syntax: the interpreter never evaluates them, so annotated scripts behave
// exactly like unannotated ones at run time.
//
// The node shapes follow the type grammar:
//
//	Type        ::= nil | true | false | String | Name['.'Name]['<' args '>']
//	              | '{' fields '}' | 'typeof' '(' expr ')'
//	              | ['<' vars '>'] '(' [types] ')' '->' Type
//	TypeSuffix  ::= { '|' Type | '&' Type | '?' }
//
// `T?` desugars to a union of T and nil, and `{T}` desugars to an indexer
// keyed by number, so the checker sees one shape.

// Type is a type annotation node.
type Type interface{ typeNode() }

// TypeRef is a named type: `number`, `Point`, `mod.Point<T>`. Prefix is the
// dotted qualifier ("mod" in `mod.Point`), empty when the name is bare.
// any, unknown, never and the primitive names are TypeRefs too: they are
// looked up in scope rather than lexed as keywords. Pack marks the
// generic type-pack form `a...`.
type TypeRef struct {
	Line   int
	Prefix string
	Name   string
	Args   []Type // type arguments of a generic instantiation
	Pack   bool   // written as `a...` (generic type pack)
}

// TypedName is one entry of a function-type parameter list: `x: number` or a
// bare `number` (Name empty).
type TypedName struct {
	Name string
	Type Type
}

// TypePackLit is an explicit type pack `(number, string, ...rest)`; it is
// only legal where a pack is required, such as a generic pack default.
type TypePackLit struct {
	Line   int
	Elems  []Type
	Vararg Type
}

// TypeNil is `nil`.
type TypeNil struct{ Line int }

// TypeStr is a string literal type: `"get"`, `'set'`.
type TypeStr struct {
	Line int
	Val  string
}

// TypeBool is the `true` or `false` singleton type.
type TypeBool struct {
	Line int
	Val  bool
}

// TypeOf is `typeof(expr)`: the type of expr as it would be inferred.
type TypeOf struct {
	Line int
	Expr Expr
}

// TypeProp is one `name: T` field of a table type.
type TypeProp struct {
	Name string
	Type Type
}

// TypeIndexer is one `[K]: V` mapping of a table type. `{T}` desugars to
// TypeIndexer{Key: TypeRef{number}, Val: T}.
type TypeIndexer struct {
	Key Type
	Val Type
}

// TypeTable is a table type `{ ... }`: named props, at most one indexer.
type TypeTable struct {
	Line    int
	Props   []TypeProp
	Indexer *TypeIndexer
}

// TypeParam is one generic parameter: `T`, `U = string` (with a default).
// Pack is the generic type-pack form `R...`; a pack default carries a
// TypeVariadic or TypePackLit in Default.
type TypeParam struct {
	Name    string
	Pack    bool
	Default Type
}

// TypeFunc is a function type: `(number) -> string`, `<T>(T) -> (T, number)`.
// Params carry optional argument names; Vararg is the `...T` pack annotation,
// nil when the signature has fixed arity.
type TypeFunc struct {
	Line      int
	Generics  []TypeParam
	Params    []TypedName
	Vararg    Type
	Rets      []Type
	RetVararg Type
}

// TypeUnion is `A | B`. Optional `T?` arrives pre-desugared as a union whose
// last part is TypeNil.
type TypeUnion struct {
	Line  int
	Parts []Type
}

// TypeInter is `A & B`.
type TypeInter struct {
	Line  int
	Parts []Type
}

// TypeVariadic is a variadic type pack `...T`.
type TypeVariadic struct {
	Line int
	Type Type
}

func (*TypeRef) typeNode()      {}
func (*TypeNil) typeNode()      {}
func (*TypeStr) typeNode()      {}
func (*TypeBool) typeNode()     {}
func (*TypeOf) typeNode()       {}
func (*TypeTable) typeNode()    {}
func (*TypePackLit) typeNode()  {}
func (*TypeFunc) typeNode()     {}
func (*TypeUnion) typeNode()    {}
func (*TypeInter) typeNode()    {}
func (*TypeVariadic) typeNode() {}

// TypeAliasStmt is `type Name<T, U = string> = T` or `export type ...`.
// `type` and `export` stay unreserved: the alias form is only recognized
// when a statement starts with the name `type` (or `export`) followed by
// another name.
type TypeAliasStmt struct {
	Line   int
	Export bool
	Name   string
	Params []TypeParam
	Rhs    Type
}

func (*TypeAliasStmt) stmtNode() {}
