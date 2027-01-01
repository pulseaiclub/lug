package runtime

import (
	"strconv"
	"strings"
)

// installDebug registers the "debug" library: debug.traceback, the standard
// error-report helper for xpcall. It reports the chain of interpreted
// functions and chunks that are running (see frames.go), with the call-site
// line when the interpreter recorded one. Go functions and library functions
// occupy no frame, like Lua's "[C]" frames.
func installDebug(e *Env) {
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "debug."+name)) }
	reg("traceback", debugTraceback)
	e.Set("debug", TableVal(lib))
}

// debugTraceback implements debug.traceback([message [, level]]): message
// followed by the call chain, starting level frames in (1, the default,
// lists everything). A message that is neither a string nor nil is returned
// unchanged, so error objects survive the usual xpcall(handler) round trip.
func debugTraceback(env *Env, args []Value) []Value {
	msg := Arg(args, 0)
	if !msg.IsNil() && !msg.IsString() {
		return []Value{msg}
	}
	level := int64(1)
	if v := Arg(args, 1); !v.IsNil() {
		n, ok := toInt64(v)
		if !ok || n < 0 {
			Errorf("bad argument #2 to 'traceback' (level out of range)")
		}
		level = n
	}
	// The report runs from the top of the chain (the running function) down
	// to the main chunk, like Lua's; level drops that many frames from the
	// top, 1 being the default.
	frames := env.framesSnapshot(max(0, level-1))

	var b strings.Builder
	if msg.IsString() {
		b.WriteString(msg.Str())
		b.WriteByte('\n')
	}
	b.WriteString("stack traceback:")
	for i := len(frames) - 1; i >= 0; i-- {
		b.WriteString("\n\t")
		writeTraceFrame(&b, frames[i], i == 0)
	}
	return []Value{String(b.String())}
}

// writeTraceFrame appends one Lua traceback line to the report.
func writeTraceFrame(b *strings.Builder, fr traceFrame, last bool) {
	loc := showChunkName(fr.src)
	b.WriteString(loc)
	if fr.line > 0 {
		if loc != "" {
			b.WriteByte(':')
		}
		var scratch [20]byte
		b.Write(strconv.AppendInt(scratch[:0], int64(fr.line), 10))
	}
	hasLoc := loc != "" || fr.line > 0
	if hasLoc {
		b.WriteString(": ")
	}
	switch {
	case fr.chunk:
		if last && hasLoc {
			b.WriteString("in main chunk")
		} else {
			b.WriteString("in chunk")
		}
	case fr.name == "":
		b.WriteString("in function <anonymous>")
	default:
		b.WriteString("in function '")
		b.WriteString(fr.name)
		b.WriteByte('\'')
	}
}

// showChunkName renders a chunk name for messages, dropping the "@file" and
// "=name" markers like Lua's traceback does.
func showChunkName(s string) string {
	if len(s) > 0 && (s[0] == '@' || s[0] == '=') {
		return s[1:]
	}
	return s
}
