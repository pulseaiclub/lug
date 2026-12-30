package types

import (
	"fmt"
	"strings"
)

// String renders a type the way it would be written in source: {T} for
// arrays, (a: T) -> R for functions, T? kept as an explicit union with nil.
func (t *Type) String() string { return printType(t, false) }

func printType(t *Type, inList bool) string {
	switch t.Kind {
	case KNil:
		return "nil"
	case KNumber:
		return "number"
	case KString:
		return "string"
	case KBoolean:
		return "boolean"
	case KThread:
		return "thread"
	case KAny, KError:
		return "any"
	case KUnknown:
		return "unknown"
	case KNever:
		return "never"
	case KStrSingleton:
		return fmt.Sprintf("%q", t.Str)
	case KBoolSingleton:
		if t.Bool {
			return "true"
		}
		return "false"
	case KGeneric:
		return t.Generic
	case KVariadic:
		if t.Elem == nil {
			return t.Generic + "..."
		}
		return "..." + printType(t.Elem, false)
	case KPackLit:
		parts := make([]string, len(t.Elems))
		for i, e := range t.Elems {
			parts[i] = printType(e, true)
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case KUnion:
		parts := make([]string, len(t.Parts))
		for i, p := range t.Parts {
			parts[i] = printType(p, p.Kind == KFunction)
		}
		return strings.Join(parts, " | ")
	case KInter:
		parts := make([]string, len(t.Parts))
		for i, p := range t.Parts {
			parts[i] = printType(p, p.Kind == KFunction)
		}
		return strings.Join(parts, " & ")
	case KTable:
		return printTable(t)
	case KFunction:
		return printFunc(t.Fn)
	case KRef:
		name := t.Ref.Name
		if t.Ref.Alias != nil {
			name = t.Ref.Alias.Name
		}
		if len(t.Ref.Args) == 0 {
			return name
		}
		args := make([]string, len(t.Ref.Args))
		for i, a := range t.Ref.Args {
			args[i] = printType(a, true)
		}
		return name + "<" + strings.Join(args, ", ") + ">"
	}
	return "any"
}

func printTable(t *Type) string {
	// {T} array shape: a number indexer with no named fields.
	if t.Indexer != nil && len(t.Props) == 0 && t.Indexer.Key.Kind == KNumber {
		return "{" + printType(t.Indexer.Val, true) + "}"
	}
	var fields []string
	for _, p := range t.Props {
		fields = append(fields, p.Name+": "+printType(p.Type, true))
	}
	if t.Indexer != nil {
		fields = append(fields, "["+printType(t.Indexer.Key, true)+"]: "+printType(t.Indexer.Val, true))
	}
	return "{" + strings.Join(fields, ", ") + "}"
}

func printFunc(fn *Func) string {
	var b strings.Builder
	if len(fn.Generics)+len(fn.PackGenerics) > 0 {
		b.WriteString("<")
		for i, g := range fn.Generics {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(g)
		}
		for _, g := range fn.PackGenerics {
			if len(fn.Generics) > 0 {
				b.WriteString(", ")
			}
			b.WriteString(g + "...")
		}
		b.WriteString(">")
	}
	b.WriteString("(")
	for i, p := range fn.Params {
		if i > 0 {
			b.WriteString(", ")
		}
		if p.Name != "" {
			b.WriteString(p.Name + ": ")
		}
		b.WriteString(printType(p.Type, true))
	}
	if fn.Vararg != nil {
		if len(fn.Params) > 0 {
			b.WriteString(", ")
		}
		b.WriteString(printType(fn.Vararg, true))
	}
	b.WriteString(") -> ")
	switch {
	case len(fn.Rets) == 0 && fn.RetTail == nil:
		b.WriteString("()")
	case len(fn.Rets) == 1 && fn.RetTail == nil:
		b.WriteString(printType(fn.Rets[0], false))
	default:
		b.WriteString("(")
		for i, r := range fn.Rets {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(printType(r, true))
		}
		if fn.RetTail != nil {
			if len(fn.Rets) > 0 {
				b.WriteString(", ")
			}
			b.WriteString(printType(fn.RetTail, true))
		}
		b.WriteString(")")
	}
	return b.String()
}
