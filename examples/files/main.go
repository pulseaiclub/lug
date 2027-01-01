// Command files shows the io library's file handles and the os file helpers:
// open, write, read with formats, seek, lines, tmpfile, and rename/remove.
// All files live in a directory the host creates and deletes, so the example
// runs offline and leaves nothing behind.
package main

import (
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/pulseaiclub/lug"
)

func main() {
	work, err := os.MkdirTemp("", "lug-files-*")
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(work) }()

	env := lug.New()
	env.Set("work", lug.String(work)) // the script builds its paths from this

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
