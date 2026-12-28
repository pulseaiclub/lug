package runtime

import (
	"sync"
	"testing"
)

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
