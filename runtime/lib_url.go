package runtime

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// installURL registers the "url" library: percent-encoding for path segments
// (escape/unescape) and for form/query strings (query_escape/query_unescape),
// building a query string from a table (query), and splitting a URL or a query
// into a table (parse/parse_query).
func installURL(e *Env) {
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "url."+name)) }

	reg("escape", func(env *Env, args []Value) []Value {
		return []Value{String(urlEscape(osStr("url.escape", args, 0)))}
	})

	reg("unescape", func(env *Env, args []Value) []Value {
		out, err := url.PathUnescape(osStr("url.unescape", args, 0))
		if err != nil {
			Errorf("url.unescape: %v", err)
		}
		return []Value{String(out)}
	})

	reg("query_escape", func(env *Env, args []Value) []Value {
		return []Value{String(url.QueryEscape(osStr("url.query_escape", args, 0)))}
	})

	reg("query_unescape", func(env *Env, args []Value) []Value {
		out, err := url.QueryUnescape(osStr("url.query_unescape", args, 0))
		if err != nil {
			Errorf("url.query_unescape: %v", err)
		}
		return []Value{String(out)}
	})

	reg("query", func(env *Env, args []Value) []Value {
		return []Value{String(urlQuery(tableArg("url.query", args, 0)))}
	})

	reg("parse", func(env *Env, args []Value) []Value {
		return []Value{TableVal(urlParse(osStr("url.parse", args, 0)))}
	})

	reg("parse_query", func(env *Env, args []Value) []Value {
		return []Value{TableVal(urlParseQuery(osStr("url.parse_query", args, 0)))}
	})

	e.Set("url", TableVal(lib))
}

// urlEscape percent-encodes everything but RFC 3986's unreserved characters
// (A-Z a-z 0-9 - . _ ~), so the result is safe in a path segment, a query
// key or value, or a form field. A space becomes %20, not '+'.
func urlEscape(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' ||
			c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0x0f])
	}
	return b.String()
}

// urlQuery renders a table as a query string: string keys, values that are
// strings, numbers, booleans or arrays of those (an array repeats the key).
// Keys are sorted, so the same table always yields the same query string.
func urlQuery(t *Table) string {
	var keys []string
	for k, _, ok := t.Next(Nil); ok; k, _, ok = t.Next(k) {
		if !k.IsString() {
			Errorf("url.query: keys must be strings, got %s", k.Type())
		}
		keys = append(keys, k.Str())
	}
	sort.Strings(keys)
	var out strings.Builder
	add := func(escapedKey, value string) {
		if out.Len() > 0 {
			out.WriteByte('&')
		}
		out.WriteString(escapedKey)
		out.WriteByte('=')
		out.WriteString(url.QueryEscape(value))
	}
	for _, key := range keys {
		escapedKey := url.QueryEscape(key)
		switch v := t.Get(String(key)); {
		case v.IsString():
			add(escapedKey, v.Str())
		case v.IsNumber():
			add(escapedKey, NumToStr(v.Num()))
		case v.Kind() == KindBool:
			add(escapedKey, strconv.FormatBool(v.BoolVal()))
		case v.Table() != nil:
			items := v.Table()
			for k, _, ok := items.Next(Nil); ok; k, _, ok = items.Next(k) {
				if !k.IsNumber() {
					Errorf("url.query: %q must be a string, number, boolean or array, got a table with %s keys", key, k.Type())
				}
			}
			for i := 1; i <= items.Len(); i++ {
				item := items.Get(Number(float64(i)))
				switch {
				case item.IsString():
					add(escapedKey, item.Str())
				case item.IsNumber():
					add(escapedKey, NumToStr(item.Num()))
				case item.Kind() == KindBool:
					add(escapedKey, strconv.FormatBool(item.BoolVal()))
				default:
					Errorf("url.query: %q[%d] must be a string, number or boolean, got %s", key, i, item.Type())
				}
			}
		default:
			Errorf("url.query: %q must be a string, number, boolean or array, got %s", key, v.Type())
		}
	}
	return out.String()
}

// urlParse splits an absolute or relative URL into its parts. The password is
// deliberately left out: a script that needs it has the original string.
func urlParse(raw string) *Table {
	u, err := url.Parse(raw)
	if err != nil {
		Errorf("url.parse: %v", err)
	}
	t := NewTable()
	set := func(name, value string) { t.Set(String(name), String(value)) }
	set("scheme", u.Scheme)
	set("host", u.Hostname())
	set("port", u.Port())
	set("path", u.Path)
	set("query", u.RawQuery)
	set("fragment", u.Fragment)
	set("user", u.User.Username())
	return t
}

// urlParseQuery decodes a query string into a table of decoded values. A key
// that appears more than once keeps its last value.
func urlParseQuery(raw string) *Table {
	values, err := url.ParseQuery(strings.TrimPrefix(raw, "?"))
	if err != nil {
		Errorf("url.parse_query: %v", err)
	}
	t := NewTable()
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := values[k]
		t.Set(String(k), String(v[len(v)-1]))
	}
	return t
}
