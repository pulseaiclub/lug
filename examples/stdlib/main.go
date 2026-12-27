// Command stdlib tours the standard-library pieces lug completes beyond
// Lua's own: utf8, string.pack, debug.traceback, time, and the os file
// helpers. Everything runs offline and prints deterministic output.
package main

import (
	"log"
	"path/filepath"
	"runtime"

	"github.com/pulseaiclub/lug"
)

func main() {
	env := lug.New()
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
	_, this, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(this), "main.lua")
}
