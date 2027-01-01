package runtime

import (
	"strings"
	"testing"
)

// pushTestFrames builds a main chunk with two functions on the chain, the
// way the interpreter would: each PushFrame carries the call-site line set
// just before it.
func pushTestFrames(e *Env) {
	e.PushChunk("@script.lua")
	e.SetCallLine(7)
	e.PushFrame("@script.lua", "inner")
	e.SetCallLine(12)
	e.PushFrame("@script.lua", "outer")
	e.SetCallLine(0)
	e.PushFrame("@other.lua", "") // anonymous, call line unknown
}

func TestDebugTracebackShape(t *testing.T) {
	e := NewWithLibraries(installDebug)
	pushTestFrames(e)
	tb := libStdCall(t, e, "debug", "traceback")
	want := "stack traceback:\n" +
		"\tother.lua: in function <anonymous>\n" +
		"\tscript.lua:12: in function 'outer'\n" +
		"\tscript.lua:7: in function 'inner'\n" +
		"\tscript.lua: in main chunk"
	if !tb.IsString() || tb.Str() != want {
		t.Fatalf("traceback =\n%s\nwant:\n%s", tb.Str(), want)
	}
}

func TestDebugTracebackMessageAndLevel(t *testing.T) {
	e := NewWithLibraries(installDebug)
	pushTestFrames(e)

	// A string message is prefixed; a non-string one passes through.
	tb := libStdCall(t, e, "debug", "traceback", String("boom"))
	if !tb.IsString() || !strings.HasPrefix(tb.Str(), "boom\nstack traceback:") {
		t.Fatalf("traceback with message = %q", tb.Str())
	}
	obj := TableVal(NewTable())
	if got := libStdCall(t, e, "debug", "traceback", obj); !RawEqual(got, obj) {
		t.Fatalf("traceback with a table = %s, want the table back", ToString(got))
	}

	// level skips frames: 2 drops the anonymous frame.
	tb = libStdCall(t, e, "debug", "traceback", Nil, Int(2))
	if !tb.IsString() || strings.Contains(tb.Str(), "<anonymous>") || !strings.Contains(tb.Str(), "in function 'inner'") {
		t.Fatalf("traceback level 2 = %q", tb.Str())
	}
	// A level past the bottom of the chain leaves only the header.
	tb = libStdCall(t, e, "debug", "traceback", Nil, Int(9))
	libStdStr(t, tb, "stack traceback:")
	libStdErr(t, "level out of range", func() { _ = libStdCall(t, e, "debug", "traceback", Nil, Int(-1)) })
	libStdErr(t, "level out of range", func() { _ = libStdCall(t, e, "debug", "traceback", Nil, Number(1.5)) })
}

func TestDebugTracebackAfterPop(t *testing.T) {
	e := NewWithLibraries(DebugLibrary)
	e.PushChunk("@main.lua")
	token := e.PushFrameToken("@old.lua", "old")
	e.PopFrameToken(token)
	e.PushFrame("=anon", "")
	e.PopFrame()
	libStdStr(t, libStdCall(t, e, "debug", "traceback"), "stack traceback:\n\tmain.lua: in main chunk")
}

func TestDebugTracebackEmpty(t *testing.T) {
	e := NewWithLibraries(installDebug)
	libStdStr(t, libStdCall(t, e, "debug", "traceback"), "stack traceback:")
}
