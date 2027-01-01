package lug_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pulseaiclub/lug"
)

// Compile documentation snippets without running network or package operations.
func TestReadmeLuaExamples(t *testing.T) {
	for _, path := range []string{
		"README.md", "examples/mapreduce/README.md", "examples/mapreduce/mr/README.md",
		"examples/publish-plugin/README.md",
	} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		for i, block := range strings.Split(text, "```lua\n")[1:] {
			src, _, _ := strings.Cut(block, "\n```")
			if _, err := lug.Compile(src, path); err != nil {
				t.Errorf("%s Lua block %d: %v", path, i+1, err)
			}
		}
	}
}

// The Go build does not compile Lua files, including modules loaded by require.
func TestExampleScripts(t *testing.T) {
	err := filepath.WalkDir("examples", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".lua" {
			return err
		}
		name := filepath.ToSlash(path)
		t.Run(name, func(t *testing.T) {
			script, err := lug.CompileFile(path)
			if name == "examples/embed/scripts/broken.lua" {
				var typed *lug.TypedCompileError
				if !errors.As(err, &typed) {
					t.Fatalf("expected a type error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// These two demos need no extra globals or external services.
			switch name {
			case "examples/module/main.lua", "examples/mapreduce/main.lua":
				env := lug.New()
				defer func() { _ = env.Close() }()
				if _, err := script.Run(env); err != nil {
					t.Fatal(err)
				}
			}
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
