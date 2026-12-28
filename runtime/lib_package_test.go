package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRequireFilePaths(t *testing.T) {
	e := NewWithLoader(func(string, string) (Fn, error) { return baseNext, nil })
	pkg := packageTable(e)
	// A bare wildcard must not turn a leading dot into an absolute path.
	pkg.Set(String("path"), String("?.lua"))
	for _, name := range []string{".outside", "../outside", "/outside", "bad\x00name"} {
		if _, _, err := findPackage(e, name); err == nil {
			t.Fatalf("accepted %q", name)
		} else if miss, ok := err.(*notFoundError); ok && len(miss.tried) > 0 {
			t.Fatalf("searched for %q at %v", name, miss.tried)
		}
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "nested", "module.lua")
	if err := os.Mkdir(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pkg.Set(String("path"), String(filepath.Join(dir, "?.lua")))
	if _, chunk, err := findPackage(e, "nested.module"); err != nil || chunk != "@"+file {
		t.Fatalf("dotted name with absolute template: %q, %v", chunk, err)
	}
	e.loader = func(string, string) (Fn, error) { return nil, nil }
	if _, _, err := findPackage(e, "nested.module"); err == nil {
		t.Fatal("accepted a nil file loader result")
	}
}

func TestRequireCloseRollsBack(t *testing.T) {
	e := NewWithLibraries(PackageLibrary, CoroutineLibrary)
	pkg := packageTable(e)
	loaded := pkg.Get(String("loaded")).Table()
	key := String("yielding")
	calls := 0
	pkg.Get(String("preload")).Table().Set(key, NewClosure(func(e *Env, _ []Value) []Value {
		calls++
		if calls == 1 {
			coroutineYield(e, []Value{key})
		}
		return []Value{Int(42)}
	}, "yielding"))
	co := newCoroutine(e, e.Get("require"), "create")
	if r := co.resume(e, []Value{key}); len(r) != 2 || r[0] != True || r[1] != key {
		t.Fatalf("resume: %v", r)
	}
	if ok, err := co.close(); ok != True {
		t.Fatalf("close: %v", err)
	}
	if got := loaded.Get(key); !got.IsNil() {
		t.Fatalf("closed load left package.loaded entry: %v", got)
	}
	for range 2 {
		if got := baseRequire(e, []Value{key})[0]; got != Int(42) || calls != 2 {
			t.Fatalf("retry/cache: got %v after %d calls", got, calls)
		}
	}
}

func TestRequireFailureAndRecursion(t *testing.T) {
	e := NewWithLibraries(PackageLibrary)
	pkg := packageTable(e)
	key := String("recursive")
	loaded := pkg.Get(String("loaded")).Table()
	calls := 0
	pkg.Get(String("preload")).Table().Set(key, NewClosure(func(e *Env, args []Value) []Value {
		calls++
		if calls == 1 {
			loaded.Set(key, String("partial"))
			ErrorString("failed")
		}
		if calls != 2 || baseRequire(e, args)[0] != True || !loaded.Get(key).IsNil() {
			t.Fatal("recursive require must return true without committing it")
		}
		return nil
	}, "recursive"))
	if err := Protect(func() { baseRequire(e, []Value{key}) }); err == nil || err.Error() != "failed" || !loaded.Get(key).IsNil() {
		t.Fatalf("failed require: error %v, cached %v", err, loaded.Get(key))
	}
	if got := baseRequire(e, []Value{key})[0]; got != True || loaded.Get(key) != True || calls != 2 {
		t.Fatalf("no-result module: got %v, cached %v, calls %d", got, loaded.Get(key), calls)
	}
}
