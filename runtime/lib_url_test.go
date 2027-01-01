package runtime

import "testing"

func TestURLEscape(t *testing.T) {
	e := libStdEnv(t)
	esc := func(name, in string) Value {
		t.Helper()
		return libStdCall(t, e, "url", name, String(in))
	}

	// Unreserved characters stay, everything else becomes %XX (space is %20,
	// not '+', so the result is safe in a path segment too).
	libStdStr(t, esc("escape", "a b/c?d=e&f"), "a%20b%2Fc%3Fd%3De%26f")
	libStdStr(t, esc("escape", "AZaz09-._~"), "AZaz09-._~")
	libStdStr(t, esc("escape", "你"), "%E4%BD%A0")
	libStdStr(t, esc("unescape", "a%20b%2Fc"), "a b/c")
	libStdStr(t, esc("unescape", "a+b"), "a+b") // '+' is literal outside a query

	// Query escaping is the form flavour: space becomes '+'.
	libStdStr(t, esc("query_escape", "a b+c&d"), "a+b%2Bc%26d")
	libStdStr(t, esc("query_escape", "AZaz09-._~"), "AZaz09-._~")
	libStdStr(t, esc("query_unescape", "a+b%2Bc"), "a b+c")

	libStdErr(t, "url.unescape: invalid URL escape", func() { esc("unescape", "%zz") })
	libStdErr(t, "url.query_unescape: invalid URL escape", func() { esc("query_unescape", "%zz") })
}

func TestURLQuery(t *testing.T) {
	e := libStdEnv(t)
	params := NewTable()
	params.Set(String("b"), Number(2))
	params.Set(String("a"), String("x y"))
	params.Set(String("flag"), True)
	params.Set(String("list +"), libStdList(String("1"), Number(2)))
	params.Set(String("skip"), TableVal(NewTable()))

	libStdStr(t, libStdCall(t, e, "url", "query", TableVal(params)), "a=x+y&b=2&flag=true&list+%2B=1&list+%2B=2")
	// The empty table produces no pairs.
	libStdStr(t, libStdCall(t, e, "url", "query", TableVal(NewTable())), "")

	badValue := NewTable()
	nested := NewTable()
	nested.Set(String("x"), Number(1))
	badValue.Set(String("a"), TableVal(nested))
	libStdErr(t, `url.query: "a" must be a string, number, boolean or array`, func() {
		libStdCall(t, e, "url", "query", TableVal(badValue))
	})

	badItem := NewTable()
	badItem.Set(String("a"), libStdList(TableVal(NewTable())))
	libStdErr(t, `url.query: "a"[1] must be a string, number or boolean`, func() {
		libStdCall(t, e, "url", "query", TableVal(badItem))
	})

	badKey := NewTable()
	badKey.Set(Number(1), String("x"))
	libStdErr(t, "url.query: keys must be strings", func() {
		libStdCall(t, e, "url", "query", TableVal(badKey))
	})
}

func TestURLParse(t *testing.T) {
	e := libStdEnv(t)
	parts := libStdCall(t, e, "url", "parse", String("https://u@api.example.com:8443/v1/chat?x=1#frag"))
	tbl := parts.Table()
	if tbl == nil {
		t.Fatalf("url.parse returned %s, want a table", parts.Type())
	}
	assertPart := func(name, want string) {
		t.Helper()
		got := tbl.Get(String(name))
		if !got.IsString() || got.Str() != want {
			t.Fatalf("url.parse %s = %s, want %q", name, ToString(got), want)
		}
	}
	assertPart("scheme", "https")
	assertPart("user", "u")
	assertPart("host", "api.example.com")
	assertPart("port", "8443")
	assertPart("path", "/v1/chat")
	assertPart("query", "x=1")
	assertPart("fragment", "frag")

	rel := libStdCall(t, e, "url", "parse", String("/v1/models?limit=5")).Table()
	libStdStr(t, rel.Get(String("path")), "/v1/models")
	libStdStr(t, rel.Get(String("query")), "limit=5")
	libStdStr(t, rel.Get(String("host")), "")

	libStdErr(t, "url.parse:", func() {
		libStdCall(t, e, "url", "parse", String("http://[::1"))
	})
}

func TestURLParseQuery(t *testing.T) {
	e := libStdEnv(t)
	got := libStdCall(t, e, "url", "parse_query", String("?a=1&b=x+y&b=2&c=%2F&amp")).Table()
	if got == nil {
		t.Fatalf("url.parse_query did not return a table")
	}
	// A repeated key keeps its last value; values are decoded.
	libStdStr(t, got.Get(String("a")), "1")
	libStdStr(t, got.Get(String("b")), "2")
	libStdStr(t, got.Get(String("c")), "/")
	libStdStr(t, got.Get(String("amp")), "")

	libStdErr(t, "url.parse_query:", func() {
		libStdCall(t, e, "url", "parse_query", String("a=%zz"))
	})
}
