package lug_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pulseaiclub/lug"
)

func TestRequireLoadsAndCachesLuaModule(t *testing.T) {
	dir := t.TempDir()
	module := filepath.Join(dir, "hello.lua")
	if err := os.WriteFile(module, []byte(`
		local M = {}
		M.value = (M.value or 0) + 1
		return M
	`), 0o644); err != nil {
		t.Fatal(err)
	}

	env := lug.New()
	path := filepath.Join(dir, "?.lua")
	env.Set("module_path", lug.String(path))
	rets, err := lug.DoString(env, `
		package.path = module_path
		local a = require("hello")
		local b = require("hello")
		return a == b, a.value, package.loaded.hello == a
	`)
	if err != nil {
		t.Fatalf("require: %v", err)
	}
	if same, ok := lug.AsBool(rets[0]); !ok || !same {
		t.Fatalf("cached module identity = %v, %v", rets[0], ok)
	}
	if value, ok := lug.AsFloat(rets[1]); !ok || value != 1 {
		t.Fatalf("module value = %v, %v", value, ok)
	}
	if loaded, ok := lug.AsBool(rets[2]); !ok || !loaded {
		t.Fatalf("package.loaded entry = %v, %v", rets[2], ok)
	}
}

func TestRequireReportsMissingModule(t *testing.T) {
	env := lug.New()
	rets, err := lug.DoString(env, `
		local ok, message = pcall(require, "does.not.exist")
		return ok, message
	`)
	if err != nil {
		t.Fatalf("pcall require: %v", err)
	}
	if ok, _ := lug.AsBool(rets[0]); ok {
		t.Fatal("missing module did not fail")
	}
	message, ok := lug.AsString(rets[1])
	if !ok || message == "" {
		t.Fatalf("missing module message = %v", rets[1])
	}
}

func TestRequireUsesPreload(t *testing.T) {
	env := lug.New()
	rets, err := lug.DoString(env, `
		package.preload.answer = function(name)
			return { name = name, value = 42 }
		end
		local answer = require("answer")
		return answer.name, answer.value
	`)
	if err != nil {
		t.Fatalf("preloaded require: %v", err)
	}
	if name, ok := lug.AsString(rets[0]); !ok || name != "answer" {
		t.Fatalf("preloaded module name = %v, %v", rets[0], ok)
	}
	if value, ok := lug.AsFloat(rets[1]); !ok || value != 42 {
		t.Fatalf("preloaded module value = %v, %v", rets[1], ok)
	}
}
