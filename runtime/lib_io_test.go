package runtime

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ioTestCall calls io.name, failing the test when it raises.
func ioTestCall(t *testing.T, e *Env, name string, args ...Value) []Value {
	t.Helper()
	var res []Value
	if err := Protect(func() { res = libStdCallN(t, e, "io", name, args...) }); err != nil {
		t.Fatalf("io.%s raised: %v", name, err)
	}
	return res
}

// ioTestMethod calls name on the handle the way a colon call does.
func ioTestMethod(t *testing.T, e *Env, f Value, name string, args ...Value) []Value {
	t.Helper()
	m := Index(e, f, String(name))
	if m.Closure() == nil {
		t.Fatalf("file.%s is %s, want a method", name, m.Type())
	}
	var res []Value
	if err := Protect(func() { res = Call(e, m, append([]Value{f}, args...)) }); err != nil {
		t.Fatalf("file:%s raised: %v", name, err)
	}
	return res
}

// ioTestMethodRaw colon-calls name on f and lets a Lua error panic through,
// so libStdErr closures can expect it.
func ioTestMethodRaw(t *testing.T, e *Env, f Value, name string, args ...Value) []Value {
	t.Helper()
	m := Index(e, f, String(name))
	if m.Closure() == nil {
		t.Fatalf("file.%s is %s, want a method", name, m.Type())
	}
	return Call(e, m, append([]Value{f}, args...))
}

// ioTestIter invokes a lines iterator once.
func ioTestIter(t *testing.T, e *Env, it Value) []Value {
	t.Helper()
	if it.Closure() == nil {
		t.Fatalf("lines iterator is %s, want a function", it.Type())
	}
	var res []Value
	if err := Protect(func() { res = Call(e, it, nil) }); err != nil {
		t.Fatalf("lines iterator raised: %v", err)
	}
	return res
}

func TestIOWriteReadRoundTrip(t *testing.T) {
	e := NewWithLibraries(installIO)
	path := filepath.Join(t.TempDir(), "round.txt")

	res := ioTestCall(t, e, "open", String(path), String("w"))
	if res[0].IsNil() {
		t.Fatalf("io.open(w) failed: %s", ToString(res[1]))
	}
	f := res[0]

	// write returns the handle for chaining, flush makes it visible
	if got := ioTestMethod(t, e, f, "write", String("hello "), String("line\n")); !RawEqual(got[0], f) {
		t.Fatalf("file:write returned %s, want the handle", ToString(got[0]))
	}
	if !RawEqual(ioTestMethod(t, e, f, "flush")[0], True) {
		t.Fatal("file:flush did not return true")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "hello line\n" {
		t.Fatalf("flushed content = %q, %v; want %q", string(data), err, "hello line\n")
	}
	ioTestMethod(t, e, f, "write", String("second\n"))
	ioTestMethod(t, e, f, "close")

	// reopen read-only (default mode "r") and read the lines back
	f = ioTestCall(t, e, "open", String(path))[0]
	libStdStr(t, ioTestMethod(t, e, f, "read", String("l"))[0], "hello line")
	libStdStr(t, ioTestMethod(t, e, f, "read", String("L"))[0], "second\n")
	if v := ioTestMethod(t, e, f, "read", String("l"))[0]; !v.IsNil() {
		t.Fatalf("read past EOF = %s, want nil", ToString(v))
	}
	if v := ioTestMethod(t, e, f, "read", String("a"))[0]; !v.IsString() || v.Str() != "" {
		t.Fatalf("read('a') at EOF = %s, want an empty string", ToString(v))
	}
	ioTestMethod(t, e, f, "close")
}

func TestIOOpenMissing(t *testing.T) {
	e := NewWithLibraries(installIO)
	res := ioTestCall(t, e, "open", String(filepath.Join(t.TempDir(), "nope.txt")))
	if !res[0].IsNil() || !res[1].IsString() || res[1].Str() == "" {
		t.Fatalf("io.open(missing) = %s, %s; want nil plus a message", ToString(res[0]), ToString(res[1]))
	}
	if !strings.Contains(res[1].Str(), "no such file") {
		t.Fatalf("open failure message %q does not name the reason", res[1].Str())
	}
}

func TestIOOpenModes(t *testing.T) {
	e := NewWithLibraries(installIO)
	dir := t.TempDir()
	path := filepath.Join(dir, "modes.txt")

	// exactly fopen's shape: first char r/w/a, one optional '+', then 'b's
	for _, mode := range []string{"", "z", "x", "b", "wr", "rz", "r++", "r+bz", "w2"} {
		libStdErr(t, "bad argument #2 to 'open' (invalid mode)", func() {
			libStdCallN(t, e, "io", "open", String(path), String(mode))
		})
	}

	f := ioTestCall(t, e, "open", String(path), String("w+b"))[0]
	ioTestMethod(t, e, f, "write", String("abc"))
	ioTestMethod(t, e, f, "close")

	// r+ reads and rewrites in place
	f = ioTestCall(t, e, "open", String(path), String("r+"))[0]
	libStdStr(t, ioTestMethod(t, e, f, "read", Int(3))[0], "abc")
	ioTestMethod(t, e, f, "seek", String("set"), Int(0))
	ioTestMethod(t, e, f, "write", String("X"))
	ioTestMethod(t, e, f, "close")
	if data, err := os.ReadFile(path); err != nil || string(data) != "Xbc" {
		t.Fatalf("after r+ rewrite: %q, %v; want %q", string(data), err, "Xbc")
	}

	// a appends; 'b' may sit anywhere after the first character
	f = ioTestCall(t, e, "open", String(path), String("a"))[0]
	ioTestMethod(t, e, f, "write", String("!"))
	ioTestMethod(t, e, f, "close")
	f = ioTestCall(t, e, "open", String(path), String("rb+"))[0]
	libStdStr(t, ioTestMethod(t, e, f, "read", String("a"))[0], "Xbc!")
	ioTestMethod(t, e, f, "close")

	// plain w truncates an existing file
	f = ioTestCall(t, e, "open", String(path), String("w"))[0]
	ioTestMethod(t, e, f, "close")
	if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
		t.Fatalf("after truncate: %q, %v; want empty", string(data), err)
	}
}

func TestIOReadFormats(t *testing.T) {
	e := NewWithLibraries(installIO)
	dir := t.TempDir()
	path := filepath.Join(dir, "fmt.txt")
	if err := os.WriteFile(path, []byte("10 -2.5e1 0x1A rest\nsecond\r\nno-newline"), 0644); err != nil {
		t.Fatal(err)
	}

	f := ioTestCall(t, e, "open", String(path))[0]
	// "n" consumes the longest parseable prefix, spaces included
	libStdNum(t, ioTestMethod(t, e, f, "read", String("n"))[0], 10)
	libStdNum(t, ioTestMethod(t, e, f, "read", String("n"))[0], -25)
	libStdNum(t, ioTestMethod(t, e, f, "read", String("n"))[0], 0x1A)
	// the position sits right after the parsed number
	libStdStr(t, ioTestMethod(t, e, f, "read", String("l"))[0], " rest")
	// "L" keeps the whole terminator
	libStdStr(t, ioTestMethod(t, e, f, "read", String("L"))[0], "second\r\n")
	// several formats in one call
	res := ioTestMethod(t, e, f, "read", String("l"), String("l"))
	libStdStr(t, res[0], "no-newline")
	if !res[1].IsNil() {
		t.Fatalf("second format past EOF = %s, want nil", ToString(res[1]))
	}
	if v := ioTestMethod(t, e, f, "read", String("l"))[0]; !v.IsNil() {
		t.Fatalf("read at EOF = %s, want nil", ToString(v))
	}
	libStdStr(t, ioTestMethod(t, e, f, "read", String("a"))[0], "")
	ioTestMethod(t, e, f, "close")

	// integer counts
	f = ioTestCall(t, e, "open", String(path))[0]
	libStdStr(t, ioTestMethod(t, e, f, "read", Int(2))[0], "10")
	libStdStr(t, ioTestMethod(t, e, f, "read", Int(0))[0], "")
	libStdStr(t, ioTestMethod(t, e, f, "read", Int(5))[0], " -2.5")
	ioTestMethod(t, e, f, "seek", String("set"), Int(0))
	libStdStr(t, ioTestMethod(t, e, f, "read", Int(1000))[0], "10 -2.5e1 0x1A rest\nsecond\r\nno-newline")
	if v := ioTestMethod(t, e, f, "read", Int(1))[0]; !v.IsNil() {
		t.Fatalf("read(1) at EOF = %s, want nil", ToString(v))
	}
	if v := ioTestMethod(t, e, f, "read", Int(0))[0]; !v.IsNil() {
		t.Fatalf("read(0) at EOF = %s, want nil", ToString(v))
	}
	ioTestMethod(t, e, f, "close")

	// invalid formats raise, with the argument position
	f = ioTestCall(t, e, "open", String(path))[0]
	libStdErr(t, "bad argument #1 to 'read' (invalid read format)", func() {
		ioTestMethodRaw(t, e, f, "read", String("x"))
	})
	libStdErr(t, "bad argument #1 to 'read' (invalid read format)", func() {
		ioTestMethodRaw(t, e, f, "read", Int(-1))
	})
	libStdErr(t, "bad argument #2 to 'read' (invalid read format)", func() {
		ioTestMethodRaw(t, e, f, "read", String("l"), Number(1.5))
	})
	ioTestMethod(t, e, f, "close")

	// "n" on garbage fails cleanly: nil, nothing consumed
	gpath := filepath.Join(dir, "garbage.txt")
	if err := os.WriteFile(gpath, []byte("garbage\n42\n"), 0644); err != nil {
		t.Fatal(err)
	}

	f = ioTestCall(t, e, "open", String(gpath))[0]
	if v := ioTestMethod(t, e, f, "read", String("n"))[0]; !v.IsNil() {
		t.Fatalf("read('n') on garbage = %s, want nil", ToString(v))
	}
	libStdStr(t, ioTestMethod(t, e, f, "read", String("l"))[0], "garbage")
	libStdNum(t, ioTestMethod(t, e, f, "read", String("n"))[0], 42)
	libStdStr(t, ioTestMethod(t, e, f, "read", String("l"))[0], "")
	ioTestMethod(t, e, f, "close")
}

func TestIOReadNumberPreservesUnreadBytes(t *testing.T) {
	for _, tc := range []struct {
		input, rest string
		number      Value
	}{
		{" \t-12.5e+2 rest", " rest", Number(-1250)},
		{"0x1p-2!", "!", Number(0.25)},
		{" 12tail", "tail", Number(12)},
		{" \tword", " \tword", Nil},
		{strings.Repeat("0", 255) + "2", "", Number(2)},
	} {
		lf := luaFile{reader: bufio.NewReader(strings.NewReader(tc.input))}
		got, ok := lf.ioReadNumber()
		if ok == tc.number.IsNil() || !RawEqual(got, tc.number) {
			t.Errorf("read number from %q = %v, %v; want %v", tc.input, got, ok, tc.number)
		}
		if rest, err := io.ReadAll(lf.reader); err != nil || string(rest) != tc.rest {
			t.Errorf("unread bytes = %q, %v; want %q", rest, err, tc.rest)
		}
	}
}

func TestIOLines(t *testing.T) {
	e := NewWithLibraries(installIO)
	dir := t.TempDir()
	path := filepath.Join(dir, "lines.txt")
	if err := os.WriteFile(path, []byte("a\nbb\nccc"), 0644); err != nil {
		t.Fatal(err)
	}

	// file:lines leaves the file open at EOF
	f := ioTestCall(t, e, "open", String(path))[0]
	it := ioTestMethod(t, e, f, "lines")[0]
	libStdStr(t, ioTestIter(t, e, it)[0], "a")
	libStdStr(t, ioTestIter(t, e, it)[0], "bb")
	libStdStr(t, ioTestIter(t, e, it)[0], "ccc")
	if v := ioTestIter(t, e, it)[0]; !v.IsNil() {
		t.Fatalf("iterator at EOF = %s, want nil", ToString(v))
	}
	if !RawEqual(ioTestMethod(t, e, f, "close")[0], True) {
		t.Fatal("file:lines must not close the file at EOF")
	}

	// io.lines with a filename closes the file at EOF
	it = ioTestCall(t, e, "lines", String(path))[0]
	libStdStr(t, ioTestIter(t, e, it)[0], "a")
	libStdStr(t, ioTestIter(t, e, it)[0], "bb")
	libStdStr(t, ioTestIter(t, e, it)[0], "ccc")
	if v := ioTestIter(t, e, it)[0]; !v.IsNil() {
		t.Fatalf("iterator at EOF = %s, want nil", ToString(v))
	}
	libStdErr(t, "attempt to use a closed file", func() { Call(e, it, nil) })

	// formats apply per iteration and are validated when the iterator is built
	npath := filepath.Join(dir, "nums.txt")
	if err := os.WriteFile(npath, []byte("1 one\n2 two\n"), 0644); err != nil {
		t.Fatal(err)
	}

	it = ioTestCall(t, e, "lines", String(npath), String("n"), String("l"))[0]
	res := ioTestIter(t, e, it)
	libStdNum(t, res[0], 1)
	libStdStr(t, res[1], " one") // the position sits right after the number
	res = ioTestIter(t, e, it)
	libStdNum(t, res[0], 2)
	libStdStr(t, res[1], " two")
	res = ioTestIter(t, e, it)
	if !res[0].IsNil() || !res[1].IsNil() {
		t.Fatalf("iterator at EOF = %s, %s; want nil, nil", ToString(res[0]), ToString(res[1]))
	}
	libStdErr(t, "invalid read format", func() {
		libStdCallN(t, e, "io", "lines", String(path), String("x"))
	})

	// a missing file raises instead of returning nil
	libStdErr(t, "lines-missing.txt", func() {
		libStdCallN(t, e, "io", "lines", String(filepath.Join(dir, "lines-missing.txt")))
	})
}

func TestIOSeek(t *testing.T) {
	e := NewWithLibraries(installIO)
	path := filepath.Join(t.TempDir(), "seek.txt")
	if err := os.WriteFile(path, []byte("0123456789"), 0644); err != nil {
		t.Fatal(err)
	}

	f := ioTestCall(t, e, "open", String(path), String("r"))[0]

	// seek reports positions indexed from 1, like Lua, while its offset
	// argument is a raw byte offset.
	libStdNum(t, ioTestMethod(t, e, f, "seek", String("set"), Int(3))[0], 4)
	libStdStr(t, ioTestMethod(t, e, f, "read", Int(2))[0], "34")
	// default whence is "cur" and default offset 0
	libStdNum(t, ioTestMethod(t, e, f, "seek")[0], 6)
	libStdNum(t, ioTestMethod(t, e, f, "seek", String("cur"), Int(-2))[0], 4)
	libStdStr(t, ioTestMethod(t, e, f, "read", Int(2))[0], "34")
	libStdNum(t, ioTestMethod(t, e, f, "seek", String("end"), Int(-4))[0], 7)
	libStdStr(t, ioTestMethod(t, e, f, "read", Int(2))[0], "67")
	libStdErr(t, "bad argument #1 to 'seek' (invalid option 'x')", func() {
		ioTestMethodRaw(t, e, f, "seek", String("x"))
	})
	ioTestMethod(t, e, f, "close")

	// seek flushes buffered writes before moving
	f = ioTestCall(t, e, "open", String(path), String("w+"))[0]
	ioTestMethod(t, e, f, "write", String("xyz"))
	libStdNum(t, ioTestMethod(t, e, f, "seek", String("set"), Int(0))[0], 1)
	libStdStr(t, ioTestMethod(t, e, f, "read", String("a"))[0], "xyz")
	ioTestMethod(t, e, f, "close")
}

func TestIODefaults(t *testing.T) {
	e := NewWithLibraries(installIO)
	dir := t.TempDir()
	outPath := filepath.Join(dir, "out.txt")
	inPath := filepath.Join(dir, "in.txt")
	if err := os.WriteFile(inPath, []byte("from file\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// io.write without arguments returns the default output and writes nothing
	def := ioTestCall(t, e, "output")[0]
	if !RawEqual(ioTestCall(t, e, "write")[0], def) {
		t.Fatal("io.write must return the default output handle")
	}

	// swap the default output by filename; io.write lands in the file
	swapped := ioTestCall(t, e, "output", String(outPath))[0]
	ioTestCall(t, e, "write", String("swapped"))
	if !RawEqual(ioTestCall(t, e, "close", swapped)[0], True) {
		t.Fatal("io.close(swapped) did not return true")
	}
	if data, err := os.ReadFile(outPath); err != nil || string(data) != "swapped" {
		t.Fatalf("redirected output = %q, %v; want %q", string(data), err, "swapped")
	}

	// swap the default input by filename; io.read comes from the file
	ioTestCall(t, e, "input", String(inPath))
	libStdStr(t, ioTestCall(t, e, "read")[0], "from file")

	// restore by handle and verify the getter
	ioTestCall(t, e, "input", def)
	if !RawEqual(ioTestCall(t, e, "input")[0], def) {
		t.Fatal("io.input(handle) did not restore the default")
	}

	// a bare method call (no receiver) runs against the default streams
	ioTestCall(t, e, "input", String(inPath))
	bare := Index(e, swapped, String("read"))
	libStdStr(t, Call1(e, bare, nil), "from file")

	// a wrong receiver is a bad argument
	libStdErr(t, "FILE* expected, got boolean", func() {
		Call(e, Index(e, swapped, String("read")), []Value{True})
	})

	// each Env keeps its own defaults
	e2 := NewWithLibraries(installIO)
	if RawEqual(ioTestCall(t, e2, "output")[0], swapped) {
		t.Fatal("a second Env inherited the swapped default output")
	}

	// invalid io.input/io.output arguments
	libStdErr(t, "bad argument #1 to 'input' (invalid file)", func() {
		libStdCallN(t, e, "io", "input", True)
	})
	libStdErr(t, "bad argument #1 to 'output' (invalid file)", func() {
		libStdCallN(t, e, "io", "output", TableVal(NewTable()))
	})
}

func TestIOClosedFile(t *testing.T) {
	e := NewWithLibraries(installIO)
	f := ioTestCall(t, e, "open", String(filepath.Join(t.TempDir(), "closed.txt")), String("w"))[0]
	if !RawEqual(ioTestMethod(t, e, f, "close")[0], True) {
		t.Fatal("close did not return true")
	}
	if s := ToStringEnv(e, f); !strings.Contains(s, "file (closed)") {
		t.Fatalf("tostring(closed file) = %q, want file (closed)", s)
	}
	for _, name := range []string{"read", "write", "lines", "flush", "seek", "close"} {
		libStdErr(t, "attempt to use a closed file", func() {
			ioTestMethodRaw(t, e, f, name)
		})
	}
	libStdErr(t, "attempt to use a closed file", func() { libStdCallN(t, e, "io", "close", f) })
}

func TestIOHandleToString(t *testing.T) {
	e := NewWithLibraries(installIO)
	io := e.Get("io")
	for _, name := range []string{"stdin", "stdout", "stderr"} {
		if Index(e, io, String(name)).Userdata() == nil {
			t.Fatalf("io.%s is not a file handle", name)
		}
	}
	if !RawEqual(ioTestCall(t, e, "output")[0], Index(e, io, String("stdout"))) {
		t.Fatal("io.output() is not io.stdout")
	}

	f := ioTestCall(t, e, "open", String(filepath.Join(t.TempDir(), "ts.txt")), String("w"))[0]
	if s := ToStringEnv(e, f); !strings.Contains(s, "file (0x") {
		t.Fatalf("tostring(file) = %q, want file (0x...)", s)
	}
	ioTestMethod(t, e, f, "close")
	if s := ToStringEnv(e, f); !strings.Contains(s, "file (closed)") {
		t.Fatalf("tostring(closed file) = %q, want file (closed)", s)
	}
}

func TestIOTmpfile(t *testing.T) {
	e := NewWithLibraries(installIO)
	f := ioTestCall(t, e, "tmpfile")[0]
	ioTestMethod(t, e, f, "write", String("tempdata"))
	ioTestMethod(t, e, f, "seek", String("set"), Int(0))
	libStdStr(t, ioTestMethod(t, e, f, "read", String("a"))[0], "tempdata")
	if !RawEqual(ioTestMethod(t, e, f, "close")[0], True) {
		t.Fatal("tmpfile close did not return true")
	}
	libStdErr(t, "attempt to use a closed file", func() { ioTestMethodRaw(t, e, f, "read", String("l")) })
}

func TestIOPopenRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell commands")
	}
	e := NewWithLibraries(installIO)
	f := ioTestCall(t, e, "popen", String("printf 'pipe hello\\nsecond line\\n'"))[0]
	libStdStr(t, ioTestMethod(t, e, f, "read", String("l"))[0], "pipe hello")
	libStdStr(t, ioTestMethod(t, e, f, "read", String("a"))[0], "second line\n")
	res := ioTestMethod(t, e, f, "close")
	if !RawEqual(res[0], True) {
		t.Fatalf("popen close = %s, want true", ToString(res[0]))
	}
	// The handle is spent like any other.
	libStdErr(t, "attempt to use a closed file", func() { ioTestMethodRaw(t, e, f, "read", String("l")) })
}

func TestIOPopenExitStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell commands")
	}
	e := NewWithLibraries(installIO)
	// Drain the pipe, then close: the child's exit status comes back the
	// way pclose reports it.
	f := ioTestCall(t, e, "popen", String("exit 4"))[0]
	for ioTestMethod(t, e, f, "read", String("l"))[0].Truth() {
	}
	res := ioTestMethod(t, e, f, "close")
	if !res[0].IsNil() || ToString(res[1]) != "exit" {
		t.Fatalf("popen exit 4 close = %v %v, want nil \"exit\"", res[0], res[1])
	}
	if code, _ := ToNumber(res[2]); code != 4 {
		t.Fatalf("popen exit 4 code = %v, want 4", res[2])
	}
	// A missing command still runs (through the shell): the shell reports
	// 127, with the child's complaint silenced.
	f = ioTestCall(t, e, "popen", String("no-such-command-in-lug-tests 2>/dev/null"))[0]
	for ioTestMethod(t, e, f, "read", String("l"))[0].Truth() {
	}
	res = ioTestMethod(t, e, f, "close")
	if !res[0].IsNil() || ToString(res[1]) != "exit" {
		t.Fatalf("popen missing command close = %v %v, want nil \"exit\"", res[0], res[1])
	}
	if code, _ := ToNumber(res[2]); code != 127 {
		t.Fatalf("popen missing command code = %v, want 127", res[2])
	}
}

func TestIOPopenIOClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell commands")
	}
	e := NewWithLibraries(installIO)
	// io.close(f) on a popen handle is pclose, exactly like f:close().
	f := ioTestCall(t, e, "popen", String("exit 5"))[0]
	for ioTestMethod(t, e, f, "read", String("l"))[0].Truth() {
	}
	got := libStdCallN(t, e, "io", "close", f)
	if !got[0].IsNil() || ToString(got[1]) != "exit" {
		t.Fatalf("io.close(popen) = %v %v, want nil \"exit\" 5", got[0], got[1])
	}
	if code, _ := ToNumber(got[2]); code != 5 {
		t.Fatalf("io.close(popen) code = %v, want 5", got[2])
	}
}

func TestIOPopenWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell commands")
	}
	e := NewWithLibraries(installIO)
	path := filepath.Join(t.TempDir(), "piped.txt")
	f := ioTestCall(t, e, "popen", String("cat > "+path), String("w"))[0]
	ioTestMethod(t, e, f, "write", String("written through a pipe\n"))
	ioTestMethod(t, e, f, "write", String("and twice"))
	if res := ioTestMethod(t, e, f, "close"); !res[0].Truth() {
		t.Fatalf("popen write close = %s, want true", ToString(res[0]))
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the piped file: %v", err)
	}
	if string(got) != "written through a pipe\nand twice" {
		t.Fatalf("piped file = %q", got)
	}
}

func TestIOPopenBadMode(t *testing.T) {
	e := NewWithLibraries(installIO)
	libStdErr(t, "invalid mode", func() {
		libStdCallN(t, e, "io", "popen", String("echo x"), String("q"))
	})
}

func TestIOPopenCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell commands")
	}
	e := NewWithLibraries(installIO)
	ctx, cancel := context.WithCancel(context.Background())
	prev := e.SetContext(ctx)
	defer e.SetContext(prev)

	f := ioTestCall(t, e, "popen", String("sleep 30"))[0]
	// Killing the Env's context kills the child; the pipe then ends and the
	// close reports the signal.
	cancel()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ioTestMethod(t, e, f, "read", String("l"))[0].IsNil() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	res := ioTestMethod(t, e, f, "close")
	if !res[0].IsNil() || ToString(res[1]) != "signal" {
		t.Fatalf("close after cancel = %v %v, want nil \"signal\"", res[0], res[1])
	}
	if sig, _ := ToNumber(res[2]); sig != 9 {
		t.Fatalf("signal = %v, want 9 (SIGKILL)", res[2])
	}
}
