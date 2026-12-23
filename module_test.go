package lug_test

import (
	"testing"

	"github.com/pulseaiclub/lug"
)

func TestCoreAndSelectedLibraries(t *testing.T) {
	core := lug.NewCore()
	if !core.Get("print").IsNil() || !core.Get("math").IsNil() {
		t.Fatal("NewCore installed standard libraries")
	}
	if !core.Get("string").IsNil() {
		t.Fatal("NewCore installed the string library")
	}

	env := lug.NewWithLibraries(lug.BaseLibrary, lug.MathLibrary)
	if env.Get("print").IsNil() || env.Get("math").IsNil() {
		t.Fatal("selected libraries were not installed")
	}
	if !env.Get("table").IsNil() || !env.Get("json").IsNil() {
		t.Fatal("unselected libraries were installed")
	}
	if _, err := lug.DoString(env, `return math.floor(3.9)`); err != nil {
		t.Fatalf("selected libraries do not run: %v", err)
	}
}

func TestLibraryListIsIndependentPerEnvironment(t *testing.T) {
	libs := lug.DefaultLibraries()
	libs = append(libs, func(env *lug.Env) { env.Set("custom", lug.String("yes")) })

	first := lug.NewWithOptions(lug.EnvOptions{Libraries: libs})
	second := lug.New()
	if got := first.Get("custom"); !got.IsString() || got.Str() != "yes" {
		t.Fatalf("custom library was not installed: %s", got.Type())
	}
	if !second.Get("custom").IsNil() {
		t.Fatal("custom library leaked into another environment")
	}

	first.Set("math", lug.Nil)
	if second.Get("math").IsNil() {
		t.Fatal("changing one environment changed another")
	}
}

func TestLoaderIsSelectedPerEnvironment(t *testing.T) {
	loader := func(source, chunkname string) (lug.Fn, error) {
		if source != "return 42" || chunkname != "=test" {
			t.Fatalf("unexpected loader input: %q, %q", source, chunkname)
		}
		return func(*lug.Env, []lug.Value) []lug.Value { return []lug.Value{lug.Int(42)} }, nil
	}
	env := lug.NewWithOptions(lug.EnvOptions{
		Libraries: []lug.Library{lug.BaseLibrary, lug.LoadLibrary},
		Loader:    loader,
	})
	rets, err := lug.DoString(env, `local f = load("return 42", "=test"); return f()`)
	if err != nil {
		t.Fatalf("custom loader: %v", err)
	}
	if n, ok := lug.AsInt(rets[0]); !ok || n != 42 {
		t.Fatalf("custom loader result = %v, %v", n, ok)
	}
}
