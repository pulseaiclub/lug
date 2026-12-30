package runtime

import (
	"sync"
	"testing"
)

func TestLoadClosureFallsBackToLoadEnv(t *testing.T) {
	loaded := NewWithOptions(EnvOptions{Loader: func(string, string) (Fn, error) {
		return func(env *Env, _ []Value) []Value {
			return []Value{env.Get("answer")}
		}, nil
	}})
	loaded.Set("answer", Int(42))
	got := baseLoad(loaded, []Value{String("return answer")})[0]
	if v := Call(nil, got, nil); !RawEqual(v[0], Int(42)) {
		t.Fatalf("nil call env returned %s, want 42", ToString(v[0]))
	}
	override := NewCore()
	override.Set("answer", Int(7))
	if v := Call(override, got, nil); !RawEqual(v[0], Int(7)) {
		t.Fatalf("explicit call env returned %s, want 7", ToString(v[0]))
	}
}

func TestInstallLoaderConcurrentSnapshots(t *testing.T) {
	defer InstallLoader(installedLoader())
	compiler := func(string, string) (Fn, error) { return baseNext, nil }
	InstallLoader(compiler)
	before := New()
	InstallLoader(nil)
	if HasLoader() || !NewWithLibraries(LoadLibrary).Get("load").IsNil() || before.Get("load").IsNil() || before.loader == nil {
		t.Fatal("clearing the default must affect only future environments")
	}

	var wg sync.WaitGroup
	wg.Go(func() {
		for range 100 {
			InstallLoader(compiler)
			InstallLoader(nil)
		}
	})
	wg.Go(func() {
		for range 10 {
			_ = HasLoader()
			for _, e := range []*Env{New(), NewWithLibraries(LoadLibrary)} {
				if e.Get("load").IsNil() != (e.loader == nil) {
					t.Error("inconsistent default loader snapshot")
				}
			}
			if !NewWithLoader(nil).Get("load").IsNil() {
				t.Error("default loader leaked into explicit options")
			}
		}
	})
	wg.Wait()
}
