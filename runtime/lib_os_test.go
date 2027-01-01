package runtime

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// osTestExit runs os.exit with args in an Env whose ExitHook records the
// code, so the test never reaches the real os.Exit.
func osTestExit(t *testing.T, args ...Value) (int, *LuaError) {
	t.Helper()
	code := -1
	e := NewWithOptions(EnvOptions{
		Libraries: []Library{installOS},
		ExitHook:  func(c int) { code = c },
	})
	err := Protect(func() { libStdCallN(t, e, "os", "exit", args...) })
	return code, err
}

func TestOSExit(t *testing.T) {
	code, err := osTestExit(t)
	if err != nil || code != 0 {
		t.Fatalf("os.exit() = hook %d, err %v; want 0, none", code, err)
	}
	code, err = osTestExit(t, Nil)
	if err != nil || code != 0 {
		t.Fatalf("os.exit(nil) = hook %d, err %v; want 0, none", code, err)
	}
	code, err = osTestExit(t, Int(7))
	if err != nil || code != 7 {
		t.Fatalf("os.exit(7) = hook %d, err %v; want 7, none", code, err)
	}
	code, err = osTestExit(t, Number(7.9))
	if err != nil || code != 7 {
		t.Fatalf("os.exit(7.9) = hook %d, err %v; want 7, none", code, err)
	}
	code, err = osTestExit(t, True)
	if err != nil || code != 0 {
		t.Fatalf("os.exit(true) = hook %d, err %v; want 0, none", code, err)
	}
	code, err = osTestExit(t, False)
	if err != nil || code != 1 {
		t.Fatalf("os.exit(false) = hook %d, err %v; want 1, none", code, err)
	}
	code, err = osTestExit(t, Int(3), True)
	if err != nil || code != 3 {
		t.Fatalf("os.exit(3, true) = hook %d, err %v; want 3, none", code, err)
	}
	code, err = osTestExit(t, Int(3), False)
	if err != nil || code != 3 {
		t.Fatalf("os.exit(3, false) = hook %d, err %v; want 3, none", code, err)
	}

	if code, err = osTestExit(t, String("oops")); err == nil ||
		!strings.Contains(err.Error(), "bad argument #1 to 'exit' (number, boolean or nil expected, got string)") {
		t.Fatalf("os.exit('oops') = hook %d, err %v; want a bad argument #1 error", code, err)
	}
	if code, err = osTestExit(t, Int(1), Int(2)); err == nil ||
		!strings.Contains(err.Error(), "bad argument #2 to 'exit' (boolean expected, got number)") {
		t.Fatalf("os.exit(1, 2) = hook %d, err %v; want a bad argument #2 error", code, err)
	}
}

// osTestExecute calls os.execute with args and returns its results without
// failing on a raised error.
func osTestExecute(t *testing.T, e *Env, args ...Value) (rets []Value, err *LuaError) {
	t.Helper()
	if e := Protect(func() { rets = libStdCallN(t, e, "os", "execute", args...) }); e != nil {
		return nil, e
	}
	return rets, nil
}

func TestOSExecute(t *testing.T) {
	e := NewWithLibraries(installOS)

	// No argument: a shell is available.
	rets, err := osTestExecute(t, e)
	if err != nil || !rets[0].Truth() || len(rets) != 1 {
		t.Fatalf("os.execute() = %v, err %v; want one true", rets, err)
	}

	// Success: true, "exit", 0.
	rets, err = osTestExecute(t, e, String("exit 0"))
	if err != nil || !rets[0].Truth() || ToString(rets[1]) != "exit" {
		t.Fatalf("os.execute('exit 0') = %v, err %v; want true \"exit\" 0", rets, err)
	}
	if code, _ := ToNumber(rets[2]); code != 0 {
		t.Fatalf("os.execute('exit 0') code = %v, want 0", rets[2])
	}

	// Failure: nil, "exit", the code.
	rets, err = osTestExecute(t, e, String("exit 3"))
	if err != nil || !rets[0].IsNil() || ToString(rets[1]) != "exit" {
		t.Fatalf("os.execute('exit 3') = %v, err %v; want nil \"exit\" 3", rets, err)
	}
	if code, _ := ToNumber(rets[2]); code != 3 {
		t.Fatalf("os.execute('exit 3') code = %v, want 3", rets[2])
	}

	// A bad argument type raises.
	if _, err = osTestExecute(t, e, True); err == nil ||
		!strings.Contains(err.Error(), "string expected, got boolean") {
		t.Fatalf("os.execute(true) err = %v, want a bad argument error", err)
	}
}

func TestOSExecuteSignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell commands")
	}
	e := NewWithLibraries(installOS)
	// The shell kills itself: the reported cause is a signal, not an exit.
	rets, err := osTestExecute(t, e, String("kill -9 $$"))
	if err != nil || !rets[0].IsNil() || ToString(rets[1]) != "signal" {
		t.Fatalf("os.execute('kill -9 $$') = %v, err %v; want nil \"signal\" 9", rets, err)
	}
	if sig, _ := ToNumber(rets[2]); sig != 9 {
		t.Fatalf("signal = %v, want 9 (SIGKILL)", rets[2])
	}
}

func TestOSRemoveRename(t *testing.T) {
	e := NewWithLibraries(installOS)
	dir := t.TempDir()
	path := filepath.Join(dir, "gone.txt")
	if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	if !RawEqual(libStdCall(t, e, "os", "remove", String(path)), True) {
		t.Fatal("os.remove(existing) did not return true")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("os.remove left the file in place")
	}
	res := libStdCallN(t, e, "os", "remove", String(path))
	if !res[0].IsNil() || !res[1].IsString() || res[1].Str() == "" {
		t.Fatalf("os.remove(missing) = %s, %s; want nil plus a message", ToString(res[0]), ToString(res[1]))
	}

	old := filepath.Join(dir, "old.txt")
	new := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(old, []byte("moved"), 0644); err != nil {
		t.Fatal(err)
	}

	if !RawEqual(libStdCall(t, e, "os", "rename", String(old), String(new)), True) {
		t.Fatal("os.rename did not return true")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("os.rename left the old file in place")
	}
	if data, err := os.ReadFile(new); err != nil || string(data) != "moved" {
		t.Fatalf("renamed content = %q, %v; want %q", string(data), err, "moved")
	}
	res = libStdCallN(t, e, "os", "rename", String(old), String(new))
	if !res[0].IsNil() || !res[1].IsString() || res[1].Str() == "" {
		t.Fatalf("os.rename(missing) = %s, %s; want nil plus a message", ToString(res[0]), ToString(res[1]))
	}
}

func TestOSTmpname(t *testing.T) {
	e := NewWithLibraries(installOS)
	a := libStdCall(t, e, "os", "tmpname")
	if !a.IsString() || a.Str() == "" {
		t.Fatalf("os.tmpname() = %s, want a path string", ToString(a))
	}
	if _, err := os.Stat(a.Str()); !os.IsNotExist(err) {
		t.Fatalf("os.tmpname() path %q already exists", a.Str())
	}
	b := libStdCall(t, e, "os", "tmpname")
	if !b.IsString() || b.Str() == a.Str() {
		t.Fatalf("os.tmpname() repeated the path %q", ToString(b))
	}
	defer func() { _ = os.Remove(a.Str()) }()
	defer func() { _ = os.Remove(b.Str()) }()

}
