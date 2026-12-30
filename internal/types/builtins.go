package types

// The builtin type environment: signatures for lug's standard library, plus
// its lug-specific libraries. Anything not listed here (io handles, debug,
// package, unknown globals) is any, so hosts that strip or replace globals
// keep checking.

// Small constructors keep the table below readable.
func sig(params []Param, rets ...*Type) *Type {
	return &Type{Kind: KFunction, Fn: &Func{Params: params, Rets: rets}}
}

func sigv(params []Param, vararg *Type, rets ...*Type) *Type {
	return &Type{Kind: KFunction, Fn: &Func{Params: params, Vararg: vararg, Rets: rets}}
}

// sigt adds a variadic return tail: `...T` after the fixed returns.
func sigt(params []Param, vararg, tail *Type, rets ...*Type) *Type {
	return &Type{Kind: KFunction, Fn: &Func{Params: params, Vararg: vararg, Rets: rets, RetTail: tail}}
}

func p(t *Type) Param                 { return Param{Type: t} }
func pn(name string, t *Type) Param   { return Param{Name: name, Type: t} }
func opt(t *Type) *Type               { return Optional(t) }
func vari(t *Type) *Type              { return Variadic(t) }
func prop(name string, t *Type) *Prop { return &Prop{Name: name, Type: t} }

// lib builds a sealed library table.
func lib(props ...*Prop) *Type {
	return &Type{Kind: KTable, Sealed: true, Props: props}
}

// genv builds assert: <T>(value: T, message...: any) -> T, the one builtin
// whose result carries its argument's type.
func genv() *Type {
	return &Type{Kind: KFunction, Fn: &Func{
		Generics: []string{"T"},
		Params:   []Param{{Name: "value", Type: Generic("T")}},
		Vararg:   vari(Any),
		Rets:     []*Type{Generic("T")},
	}}
}

// Signatures are immutable, so embedding hosts can compile concurrently
// without rebuilding the standard library for every chunk.
var builtins = builtinGlobals()

func builtinGlobals() map[string]*Type {
	stringLib := lib(
		prop("len", sig([]Param{p(String)}, Number)),
		prop("sub", sig([]Param{p(String), p(Number), p(opt(Number))}, String)),
		prop("upper", sig([]Param{p(String)}, String)),
		prop("lower", sig([]Param{p(String)}, String)),
		prop("rep", sig([]Param{p(String), p(Number), p(opt(String))}, String)),
		prop("reverse", sig([]Param{p(String)}, String)),
		prop("byte", sigt([]Param{p(String), p(opt(Number)), p(opt(Number))}, nil, vari(Number))),
		prop("char", sigv(nil, vari(Number), String)),
		prop("format", sigv([]Param{p(String)}, vari(Any), String)),
		prop("find", sigt([]Param{p(String), p(String), p(opt(Number)), p(opt(Boolean))},
			nil, vari(Any), opt(Number), opt(Number))),
		prop("match", sigt([]Param{p(String), p(String), p(opt(Number))}, nil, vari(Any))),
		prop("gmatch", sig([]Param{p(String), p(String)}, sigt(nil, nil, vari(String)))),
		prop("gsub", sig([]Param{p(String), p(String), p(Any), p(opt(Number))}, String, Number)),
		prop("pack", sigv([]Param{p(String)}, vari(Any), String)),
		prop("unpack", sigt([]Param{p(String), p(String), p(opt(Number))}, nil, vari(Any))),
		prop("packsize", sig([]Param{p(String)}, Number)),
	)
	tableLib := lib(
		// insert takes (t, v) or (t, pos, v); the slots stay any so both
		// forms check without overloads
		prop("insert", sig([]Param{p(Table), p(Any), p(opt(Any))})),
		prop("remove", sig([]Param{p(Table), p(opt(Number))}, Any)),
		prop("concat", sig([]Param{p(Table), p(opt(String)), p(opt(Number)), p(opt(Number))}, String)),
		prop("sort", sig([]Param{p(Table), p(opt(sig([]Param{p(Any), p(Any)}, Boolean)))})),
		prop("unpack", sigt([]Param{p(Table), p(opt(Number)), p(opt(Number))}, nil, vari(Any))),
		prop("pack", sigv(nil, vari(Any), Table)),
	)
	mathLib := lib(
		prop("floor", sig([]Param{p(Number)}, Number)),
		prop("ceil", sig([]Param{p(Number)}, Number)),
		prop("abs", sig([]Param{p(Number)}, Number)),
		prop("sqrt", sig([]Param{p(Number)}, Number)),
		prop("exp", sig([]Param{p(Number)}, Number)),
		prop("log", sig([]Param{p(Number), p(opt(Number))}, Number)),
		prop("sin", sig([]Param{p(Number)}, Number)),
		prop("cos", sig([]Param{p(Number)}, Number)),
		prop("tan", sig([]Param{p(Number)}, Number)),
		prop("fmod", sig([]Param{p(Number), p(Number)}, Number)),
		prop("modf", sig([]Param{p(Number)}, Number, Number)),
		prop("max", sigv([]Param{p(Number)}, vari(Number), Number)),
		prop("min", sigv([]Param{p(Number)}, vari(Number), Number)),
		prop("random", sig([]Param{p(opt(Number)), p(opt(Number))}, Number)),
		prop("randomseed", sig([]Param{p(opt(Number))})),
		prop("tointeger", sig([]Param{p(Any)}, opt(Number))),
		prop("type", sig([]Param{p(Any)}, opt(String))),
		prop("huge", Number),
		prop("pi", Number),
		prop("maxinteger", Number),
		prop("mininteger", Number),
	)
	coroutineLib := lib(
		prop("create", sig([]Param{p(Any)}, Thread)),
		prop("resume", sigt([]Param{p(Thread)}, vari(Any), vari(Any), Boolean)),
		prop("yield", sigt(nil, vari(Any), vari(Any))),
		prop("status", sig([]Param{p(Thread)}, String)),
		prop("wrap", sig([]Param{p(Any)}, AnyFunc)),
		prop("isyieldable", sig(nil, Boolean)),
		prop("close", sig([]Param{p(Thread)}, Boolean, Any)),
	)
	utf8Lib := lib(
		prop("char", sigv(nil, vari(Number), String)),
		prop("codepoint", sigt([]Param{p(String), p(opt(Number)), p(opt(Number))}, nil, vari(Number))),
		prop("len", sig([]Param{p(String), p(opt(Number)), p(opt(Number))}, opt(Number), opt(Number))),
		prop("offset", sig([]Param{p(String), p(opt(Number)), p(opt(Number))}, opt(Number))),
		prop("charpattern", String),
	)
	osLib := lib(
		prop("time", sigv(nil, vari(Any), Number)),
		prop("clock", sig(nil, Number)),
		prop("date", sig([]Param{p(opt(String)), p(opt(Number))}, Any)),
		prop("difftime", sig([]Param{p(Number), p(opt(Number))}, Number)),
		prop("getenv", sig([]Param{p(String)}, opt(String))),
		prop("exit", sig([]Param{p(opt(Union(Number, Boolean))), p(opt(Boolean))})),
		prop("execute", sig([]Param{p(opt(String))}, opt(Boolean), opt(String), opt(Number))),

		prop("remove", sig([]Param{p(String)}, opt(Boolean), opt(String))),
		prop("rename", sig([]Param{p(String), p(String)}, opt(Boolean), opt(String))),
		prop("tmpname", sig(nil, String)),
	)
	jsonLib := lib(
		prop("encode", sig([]Param{p(Any)}, String)),
		prop("decode", sig([]Param{p(String)}, Any)),
		prop("array", sig([]Param{p(opt(Table))}, Table)),
		prop("null", Any), // runtime userdata sentinel, not a Lua table
	)
	httpLib := lib(
		prop("serve", sig([]Param{p(Table)}, Table)),
		prop("request", sig([]Param{p(Table)}, Table)),
		prop("open", sig([]Param{p(Table)}, Table)),
		prop("sse", sig([]Param{p(Table), p(opt(sig([]Param{p(Table)}, Boolean)))})),
	)
	base64Lib := lib(
		prop("encode", sig([]Param{p(String)}, String)),
		prop("decode", sig([]Param{p(String)}, String)),
		prop("url_encode", sig([]Param{p(String)}, String)),
		prop("url_decode", sig([]Param{p(String)}, String)),
	)
	urlLib := lib(
		prop("escape", sig([]Param{p(String)}, String)),
		prop("unescape", sig([]Param{p(String)}, String)),
		prop("query_escape", sig([]Param{p(String)}, String)),
		prop("query_unescape", sig([]Param{p(String)}, String)),
		prop("query", sig([]Param{p(Table)}, String)),
		prop("parse", sig([]Param{p(String)}, Table)),
		prop("parse_query", sig([]Param{p(String)}, Table)),
	)
	cryptoLib := lib(
		prop("md5", sig([]Param{p(String)}, String)),
		prop("sha1", sig([]Param{p(String)}, String)),
		prop("sha256", sig([]Param{p(String)}, String)),
		prop("hmac_md5", sig([]Param{p(String), p(String)}, String)),
		prop("hmac_sha1", sig([]Param{p(String), p(String)}, String)),
		prop("hmac_sha256", sig([]Param{p(String), p(String)}, String)),
		prop("random_bytes", sig([]Param{p(Number)}, String)),
	)
	hexLib := lib(
		prop("encode", sig([]Param{p(String)}, String)),
		prop("decode", sig([]Param{p(String)}, String)),
	)
	timeLib := lib(
		prop("now", sig(nil, Number)),
		prop("now_ms", sig(nil, Number)),
		prop("sleep", sig([]Param{p(Number)})),
	)
	pkgLib := lib(
		prop("add", sig([]Param{p(Table)})),
		prop("list", sig(nil, Table)),
		prop("remove", sig([]Param{p(String)})),
		prop("root", sig([]Param{p(opt(String))})),
		prop("path", sig(nil, String)),
	)
	debugLib := lib(
		prop("traceback", sig([]Param{p(opt(Any)), p(opt(Number))}, String)),
	)

	return map[string]*Type{
		"print":    sigv(nil, vari(Any)),
		"type":     sig([]Param{p(Any)}, String),
		"tostring": sig([]Param{p(Any)}, String),
		"tonumber": sig([]Param{p(Any), p(opt(Number))}, opt(Number)),
		"error":    sigv([]Param{p(Any), p(opt(Number))}, nil),
		"assert":   genv(),
		"pcall":    sigt([]Param{p(Any)}, vari(Any), vari(Any), Boolean),
		"xpcall":   sigt([]Param{p(Any), p(Any)}, vari(Any), vari(Any), Boolean),
		"select":   sigt([]Param{pn("index", opt(Union(Number, Str("#"))))}, vari(Any), vari(Any)),
		"next":     sig([]Param{p(Table), p(opt(Any))}, Any, Any),
		"pairs":    sig([]Param{p(Any)}, AnyFunc),
		"ipairs":   sig([]Param{p(Any)}, AnyFunc),
		"rawget":   sig([]Param{p(Table), p(Any)}, Any),
		"rawset":   sig([]Param{p(Table), p(Any), p(Any)}, Table),
		"rawequal": sig([]Param{p(Any), p(Any)}, Boolean),
		"rawlen":   sig([]Param{p(Table)}, Number),
		// setmetatable stays gradual: the result may behave like anything
		// the metatable defines.
		"setmetatable":   sig([]Param{p(Any), p(Any)}, Any),
		"getmetatable":   sig([]Param{p(Any)}, Table),
		"collectgarbage": sigv([]Param{p(opt(String))}, vari(Any), Any),
		"load":           sig([]Param{p(String), p(opt(String))}, opt(AnyFunc), opt(String)),
		"loadfile":       sig([]Param{p(String), p(opt(String))}, opt(AnyFunc), opt(String)),
		"dofile":         sig([]Param{p(opt(String))}, Any),
		"require":        sig([]Param{p(String)}, Any),
		"_VERSION":       String,

		"string":    stringLib,
		"table":     tableLib,
		"math":      mathLib,
		"os":        osLib,
		"coroutine": coroutineLib,
		"utf8":      utf8Lib,
		"debug":     debugLib,
		"io":        Any,
		"package":   Any,
		"_G":        Any,

		"json":   jsonLib,
		"http":   httpLib,
		"base64": base64Lib,
		"url":    urlLib,
		"crypto": cryptoLib,
		"hex":    hexLib,
		"time":   timeLib,
		"pkg":    pkgLib,
	}
}
