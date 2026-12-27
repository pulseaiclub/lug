// Command coroutines shows the coroutine library working end to end: the
// create/resume/yield ping-pong, a generator built with coroutine.wrap,
// yielding from inside pcall and from a host (Go) function, status
// transitions, error propagation across resume, and coroutine.close
// reclaiming a suspended coroutine. Everything runs offline; the host binds
// one Go function the Lua side yields from, to show that host code
// participates in the protocol too.
package main

import (
	"log"
	"path/filepath"
	goruntime "runtime"

	"github.com/pulseaiclub/lug"
)

func main() {
	env := lug.New()

	// host_step is a Go function the coroutine body calls: it hands a step
	// to the script by yielding, then returns whatever the next resume
	// passes back in. Go functions can yield exactly like interpreted ones,
	// because the whole body goroutine parks on the yield.
	yieldFn := env.Get("coroutine").Table().Get(lug.String("yield"))
	lug.Bind(env, "host_step", func(step string) string {
		rets, err := lug.CallErr(env, yieldFn, lug.String(step))
		if err != nil {
			return ""
		}
		back := lug.Get[string](rets, 0)
		return back
	})

	script, err := lug.CompileFile(exampleScript())
	if err != nil {
		log.Fatal(err)
	}
	if _, err := script.Run(env); err != nil {
		log.Fatal(err)
	}
}

// exampleScript sits next to this file, so the example runs from any directory.
func exampleScript() string {
	_, this, _, _ := goruntime.Caller(0)
	return filepath.Join(filepath.Dir(this), "main.lua")
}
