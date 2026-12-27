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
	frames := env.framesSnapshot()
	if skip := int(level - 1); skip > 0 {
		if skip >= len(frames) {
			frames = nil
		} else {
			frames = frames[:len(frames)-skip]
		}
	}

	var b strings.Builder
	if msg.IsString() {
		b.WriteString(msg.Str())
		b.WriteByte('\n')
	}
	b.WriteString("stack traceback:")
	for i := len(frames) - 1; i >= 0; i-- {
		b.WriteString("\n\t")
		b.WriteString(traceFrameText(frames[i], i == 0))
	}
	return []Value{String(b.String())}
}

// traceFrameText renders one traceback line, matching Lua's shape:
// "chunk:line: in function 'name'" for functions, "chunk: in main chunk"
// for the chain's chunk.
func traceFrameText(fr traceFrame, last bool) string {
	loc := showChunkName(fr.src)
	if fr.line > 0 {
		if loc != "" {
			loc += ":"
		}
		loc += strconv.Itoa(fr.line)
	}
	if fr.chunk {
		if loc == "" {
			return "in chunk"
		}
		if last {
			return loc + ": in main chunk"
		}
		return loc + ": in chunk"
	}
	name := fr.name
	if name == "" {
		// Anonymous: Lua points at the definition site; we know at most the
		// call site.
		if loc == "" {
			return "in function <anonymous>"
		}
		return loc + ": in function <anonymous>"
	}
	if loc != "" {
		return loc + ": in function '" + name + "'"
	}
	return "in function '" + name + "'"
}

// showChunkName renders a chunk name for messages, dropping the "@file" and
// "=name" markers like Lua's traceback does.
func showChunkName(s string) string {
	if len(s) > 0 && (s[0] == '@' || s[0] == '=') {
		return s[1:]
	}
	return s
}
