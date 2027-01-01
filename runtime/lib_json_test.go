package runtime

import (
	"math"
	"strings"
	"testing"
)

func jsonNullOf(e *Env) Value {
	return Index(e, e.Get("json"), String("null"))
}

func TestJSONEncodePrimitives(t *testing.T) {
	e := libStdEnv(t)
	cases := []struct {
		in   Value
		want string
	}{
		{Nil, "null"},
		{True, "true"},
		{False, "false"},
		{Number(1), "1"},
		{Number(1.5), "1.5"},
		{Number(-0.25), "-0.25"},
		{String(""), `""`},
		{String("hi"), `"hi"`},
		{String("a\"b\\c"), `"a\"b\\c"`},
		{String("line\nbreak\ttab"), `"line\nbreak\ttab"`},
		{String("\x01"), `"\u0001"`},
		{String("你好, world"), `"你好, world"`},
		{String("bad\xffutf8"), `"bad\ufffdutf8"`},
		{jsonNullOf(e), "null"},
	}
	for _, tc := range cases {
		got := libStdCall(t, e, "json", "encode", tc.in)
		libStdStr(t, got, tc.want)
	}
}

func TestJSONEncodeTables(t *testing.T) {
	e := libStdEnv(t)

	// A dense 1-based table is an array.
	libStdStr(t, libStdCall(t, e, "json", "encode", libStdList(Number(1), String("two"), True)), `[1,"two",true]`)

	// String keys keep their insertion order, so output is reproducible.
	obj := NewTable()
	obj.Set(String("b"), Number(2))
	obj.Set(String("removed"), Number(3))
	obj.Set(String("a"), Number(1))
	obj.Set(String("removed"), Nil)
	libStdStr(t, libStdCall(t, e, "json", "encode", TableVal(obj)), `{"b":2,"a":1}`)

	// Nested tables and arrays.
	nested := NewTable()
	emptyArray := libStdCall(t, e, "json", "array")
	nested.Set(String("list"), libStdList(libStdList(Number(1)), emptyArray))
	nested.Set(String("empty"), TableVal(NewTable()))
	libStdStr(t, libStdCall(t, e, "json", "encode", TableVal(nested)), `{"list":[[1],[]],"empty":{}}`)

	// An empty table is an object; json.array says it means an array.
	libStdStr(t, libStdCall(t, e, "json", "encode", TableVal(NewTable())), `{}`)
	libStdStr(t, libStdCall(t, e, "json", "encode", libStdCall(t, e, "json", "array")), `[]`)
	added := libStdList(Number(1))
	marked := libStdCall(t, e, "json", "array", added)
	libStdStr(t, libStdCall(t, e, "json", "encode", marked), `[1]`)
	// json.array marks the table it is given rather than copying it.
	if marked.Table() != added.Table() {
		t.Fatalf("json.array copied the table instead of marking it")
	}
	// A metatable the table already had keeps its entries.
	prev := NewTable()
	prev.Set(String("marker"), String("keep"))
	added.Table().SetMetatable(prev)
	marked = libStdCall(t, e, "json", "array", added)
	if got := marked.Table().Metatable().Get(String("marker")); !RawEqual(got, String("keep")) {
		t.Fatalf("json.array dropped the previous metatable's entries: marker = %s", ToString(got))
	}
	libStdStr(t, libStdCall(t, e, "json", "encode", marked), `[1]`)
}

func TestJSONEncodeErrors(t *testing.T) {
	e := libStdEnv(t)
	enc := func(v Value) func() {
		return func() { libStdCall(t, e, "json", "encode", v) }
	}

	libStdErr(t, "JSON numbers must be finite", enc(Number(math.NaN())))
	libStdErr(t, "JSON numbers must be finite", enc(Number(math.Inf(1))))
	libStdErr(t, "cannot encode a function", enc(NewClosure(func(*Env, []Value) []Value { return nil }, "f")))
	libStdErr(t, "userdata", enc(UserdataVal(NewUserdata(struct{}{}))))

	mixed := NewTable()
	mixed.Set(Number(1), String("x"))
	mixed.Set(String("k"), String("v"))
	libStdErr(t, "both array items and string keys", enc(TableVal(mixed)))

	sparse := NewTable()
	sparse.Set(Number(2), String("x"))
	libStdErr(t, "not a 1-based array index", enc(TableVal(sparse)))

	frac := NewTable()
	frac.Set(Number(1.5), String("x"))
	libStdErr(t, "not a 1-based array index", enc(TableVal(frac)))

	boolKey := NewTable()
	boolKey.Set(True, String("x"))
	libStdErr(t, "a boolean key", enc(TableVal(boolKey)))

	marked := NewTable()
	marked.Set(String("k"), Number(1))
	libStdErr(t, "json.array table cannot have string keys", enc(libStdCall(t, e, "json", "array", TableVal(marked))))

	self := NewTable()
	self.Set(String("me"), TableVal(self))
	libStdErr(t, "contains itself", enc(TableVal(self)))

	libStdErr(t, "table expected", func() { libStdCall(t, e, "json", "array", String("no")) })
}

func TestJSONDecode(t *testing.T) {
	e := libStdEnv(t)

	// Objects become tables with sorted keys; arrays are 1-based.
	got := libStdCall(t, e, "json", "decode", String(`{"b":[1,2,{"c":true}],"a":"x"}`))
	tbl := got.Table()
	if tbl == nil {
		t.Fatalf("decode returned %s, want a table", got.Type())
	}
	libStdStr(t, tbl.Get(String("a")), "x")
	list := tbl.Get(String("b")).Table()
	if list == nil || list.Len() != 3 {
		t.Fatalf("b = %s, want a 3-item array", ToString(tbl.Get(String("b"))))
	}
	libStdNum(t, list.Get(Number(1)), 1)
	libStdNum(t, list.Get(Number(2)), 2)
	if !RawEqual(list.Get(Number(3)).Table().Get(String("c")), True) {
		t.Fatalf("b[3].c = %s, want true", ToString(list.Get(Number(3)).Table().Get(String("c"))))
	}
	// pairs() order follows the sorted keys, so it is deterministic.
	var keys []string
	for k, _, ok := tbl.Next(Nil); ok; k, _, ok = tbl.Next(k) {
		keys = append(keys, k.Str())
	}
	if strings.Join(keys, ",") != "a,b" {
		t.Fatalf("object key order = %v, want [a b]", keys)
	}

	// Numbers are float64; null is json.null, not nil (the key stays present).
	got = libStdCall(t, e, "json", "decode", String(`{"n":3,"z":null}`))
	tbl = got.Table()
	libStdNum(t, tbl.Get(String("n")), 3)
	if !RawEqual(tbl.Get(String("z")), jsonNullOf(e)) {
		t.Fatalf("null field = %s, want json.null", ToString(tbl.Get(String("z"))))
	}
	// json.null survives a round trip.
	libStdStr(t, libStdCall(t, e, "json", "encode", got), `{"n":3,"z":null}`)

	libStdStr(t, libStdCall(t, e, "json", "decode", String(`"plain"`)), "plain")
	libStdItems(t, libStdCall(t, e, "json", "decode", String(`[1,"two",false,null]`)),
		Number(1), String("two"), False, jsonNullOf(e))
}

func TestJSONDecodeErrors(t *testing.T) {
	e := libStdEnv(t)
	dec := func(s string) func() {
		return func() { libStdCall(t, e, "json", "decode", String(s)) }
	}
	libStdErr(t, "invalid character", dec(`{"a":}`))
	libStdErr(t, "line 1, column 6", dec(`{"a":}`))
	libStdErr(t, "unexpected end of JSON input", dec(`{"a":`))
	libStdErr(t, "line 2, column 5", dec("{\n\"a\" x}"))
	libStdErr(t, "after top-level value", dec(`{} {}`))
	libStdErr(t, "bad argument #1 to 'decode' (string expected, got number)", func() {
		libStdCall(t, e, "json", "decode", Number(1))
	})
}
