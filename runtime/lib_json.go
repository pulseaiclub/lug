package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// jsonNull is the value behind json.null: JSON's null, distinct from Lua's
// nil, which means the field is absent. It is a single shared userdata, so
// json.null == json.null holds and the encoder recognises it.
type jsonNull struct{}

var jsonNullValue = func() *Userdata {
	meta := NewTable()
	meta.Set(String("__tostring"), NewClosure(func(*Env, []Value) []Value {
		return []Value{String("null")}
	}, "json.null"))
	u := NewUserdata(jsonNull{})
	u.SetMetatable(meta)
	return u
}()

// jsonArrayMeta marks a table as a JSON array through its metatable, so an
// empty table still encodes as "[]" rather than "{}". Lua tables are the same
// shape for arrays and objects; json.array is how a script states which one it
// means. Entries an existing metatable had are kept.
func jsonArrayMeta(prev *Table) *Table {
	meta := NewTable()
	if prev != nil {
		for k, v, ok := prev.Next(Nil); ok; k, v, ok = prev.Next(k) {
			meta.Set(k, v)
		}
	}
	meta.Set(String("__json_array"), True)
	return meta
}

func installJSON(e *Env) {
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "json."+name)) }

	reg("encode", func(env *Env, args []Value) []Value {
		return []Value{String(encodeJSON(Arg(args, 0)))}
	})

	reg("decode", func(env *Env, args []Value) []Value {
		v := Arg(args, 0)
		if !v.IsString() {
			Errorf("bad argument #1 to 'decode' (string expected, got %s)", v.Type())
		}
		decoded, err := decodeJSON(v.Str())
		if err != nil {
			Errorf("json.decode: %v", err)
		}
		return []Value{decoded}
	})

	// json.array() returns a new empty array; json.array(t) marks t as one.
	reg("array", func(env *Env, args []Value) []Value {
		t := NewTable()
		if v := Arg(args, 0); !v.IsNil() {
			if v.Table() == nil {
				Errorf("bad argument #1 to 'array' (table expected, got %s)", v.Type())
			}
			t = v.Table()
		}
		t.SetMetatable(jsonArrayMeta(t.Metatable()))
		return []Value{TableVal(t)}
	})

	lib.Set(String("null"), UserdataVal(jsonNullValue))
	e.Set("json", TableVal(lib))
}

// encodeJSON renders a Lua value as compact JSON, raising a Lua error for
// values JSON cannot represent. Shared by json.encode and the http library's
// json request option, so both report the same errors.
func encodeJSON(v Value) string {
	enc := &jsonEncoder{stack: make(map[*Table]bool)}
	enc.write(v)
	return enc.buf.String()
}

type jsonEncoder struct {
	buf   strings.Builder
	stack map[*Table]bool // tables being encoded, to catch self-reference
}

func (j *jsonEncoder) write(v Value) {
	switch v.Kind() {
	case KindNil:
		j.buf.WriteString("null")
	case KindBool:
		if v.BoolVal() {
			j.buf.WriteString("true")
		} else {
			j.buf.WriteString("false")
		}
	case KindNumber:
		f := v.Num()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			Errorf("json: cannot encode %s: JSON numbers must be finite", NumToStr(f))
		}
		var scratch [32]byte
		j.buf.Write(strconv.AppendFloat(scratch[:0], f, 'g', -1, 64))
	case KindString:
		j.writeString(v.Str())
	case KindTable:
		j.writeTable(v.Table())
	case KindUserdata:
		if v.Userdata() == jsonNullValue {
			j.buf.WriteString("null")
			return
		}
		Errorf("json: cannot encode a userdata value (only json.null encodes as null)")
	default:
		Errorf("json: cannot encode a %s value", v.Type())
	}
}

// writeString escapes s as a JSON string. Invalid UTF-8 becomes U+FFFD, as
// Go's encoding/json does, so the output is always valid JSON.
func (j *jsonEncoder) writeString(s string) {
	j.buf.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch c {
			case '"':
				j.buf.WriteString(`\"`)
			case '\\':
				j.buf.WriteString(`\\`)
			case '\n':
				j.buf.WriteString(`\n`)
			case '\r':
				j.buf.WriteString(`\r`)
			case '\t':
				j.buf.WriteString(`\t`)
			case '\b':
				j.buf.WriteString(`\b`)
			case '\f':
				j.buf.WriteString(`\f`)
			default:
				if c < 0x20 {
					const hex = "0123456789abcdef"
					j.buf.WriteString(`\u00`)
					j.buf.WriteByte(hex[c>>4])
					j.buf.WriteByte(hex[c&0xf])
				} else {
					j.buf.WriteByte(c)
				}
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			j.buf.WriteString(`\ufffd`)
		} else {
			j.buf.WriteString(s[i : i+size])
		}
		i += size
	}
	j.buf.WriteByte('"')
}

// writeTable encodes a table as a JSON array or object. The array part (a
// dense 1..n array) is an array; string keys make an object; an empty table
// is an object unless json.array marked it. Mixing the two is an error rather
// than a guess.
func (j *jsonEncoder) writeTable(t *Table) {
	if j.stack[t] {
		Errorf("json: cannot encode a table that contains itself")
	}
	j.stack[t] = true
	defer delete(j.stack, t)

	marked := t.Metatable() != nil && t.Metatable().Get(String("__json_array")).Truth()
	n := t.Len()
	keys := make([]string, 0, 4)
	// Array slots are already valid 1-based keys. Only inspect the hash part.
	for _, entry := range t.order {
		k := entry.key
		switch k.Kind() {
		case KindNil: // deleted hash key
		case KindNumber:
			f := k.Num()
			if f != math.Trunc(f) || f < 1 || f > float64(n) {
				Errorf("json: table key %s is not a 1-based array index", NumToStr(f))
			}
		case KindString:
			keys = append(keys, k.Str())
		default:
			Errorf("json: cannot encode a table with a %s key", k.Type())
		}
	}
	if len(keys) > 0 && n > 0 {
		Errorf("json: cannot encode a table with both array items and string keys")
	}
	if marked && len(keys) > 0 {
		Errorf("json: a json.array table cannot have string keys")
	}

	switch {
	case n > 0 || (marked && len(keys) == 0):
		j.buf.WriteByte('[')
		for i, item := range t.arr {
			if i > 0 {
				j.buf.WriteByte(',')
			}
			j.write(item)
		}
		j.buf.WriteByte(']')
	default:
		j.buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				j.buf.WriteByte(',')
			}
			j.writeString(k)
			j.buf.WriteByte(':')
			j.write(t.Get(String(k)))
		}
		j.buf.WriteByte('}')
	}
}

// decodeJSON parses one JSON text into Lua values: objects and arrays become
// tables, numbers become float64 (lug's only number type), and null becomes
// json.null.
func decodeJSON(text string) (Value, error) {
	var raw any
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return Nil, jsonUnmarshalError(text, err)
	}
	return jsonToValue(raw), nil
}

func jsonToValue(v any) Value {
	switch x := v.(type) {
	case nil:
		return UserdataVal(jsonNullValue)
	case bool:
		return Bool(x)
	case float64:
		return Number(x)
	case string:
		return String(x)
	case []any:
		t := NewTableCap(len(x), 0)
		for i, item := range x {
			t.Set(Number(float64(i+1)), jsonToValue(item))
		}
		return TableVal(t)
	case map[string]any:
		// Keys sorted: Go maps iterate randomly, and lug tables keep insertion
		// order, so sorting is what makes pairs() deterministic here.
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		t := NewTableCap(0, len(keys))
		for _, k := range keys {
			t.Set(String(k), jsonToValue(x[k]))
		}
		return TableVal(t)
	}
	return Nil
}

// jsonUnmarshalError adds the line and column of a syntax or type error, since
// encoding/json only reports a byte offset.
func jsonUnmarshalError(text string, err error) error {
	var (
		syntax *json.SyntaxError
		typ    *json.UnmarshalTypeError
	)
	switch {
	case errors.As(err, &syntax):
		line, col := jsonPosition(text, syntax.Offset)
		return fmt.Errorf("%s (line %d, column %d)", syntax.Error(), line, col)
	case errors.As(err, &typ):
		// The value text is quoted: `json: cannot unmarshal ...` says what.
		msg := strings.TrimPrefix(typ.Error(), "json: ")
		if typ.Offset > 0 {
			line, col := jsonPosition(text, typ.Offset)
			return fmt.Errorf("%s (line %d, column %d)", msg, line, col)
		}
		return errors.New(msg)
	}
	return err
}

// jsonPosition converts encoding/json's 1-based byte offset into a 1-based
// line and column.
func jsonPosition(text string, offset int64) (line, col int) {
	if offset < 1 {
		offset = 1
	}
	if int(offset) > len(text) {
		offset = int64(len(text))
	}
	line, col = 1, 1
	for i := 0; i < int(offset)-1; i++ {
		if text[i] == '\n' {
			line++
			col = 1
			continue
		}
		col++
	}
	return line, col
}
