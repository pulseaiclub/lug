package lug_test

// Tests for the type-checking API: checking never runs the script, and
// unannotated code produces no errors.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pulseaiclub/lug"
)

func TestCheckString(t *testing.T) {
	errs, err := lug.CheckString(`
		local function double(x: number): number return x * 2 end
		print(double(21))
		print(double("no"))
		local anything = unknownGlobal.value()
		anything:anything(anything)
	`, "check.lua")
	if err != nil {
		t.Fatalf("CheckString: %v", err)
	}
	if len(errs) != 1 {
		t.Fatalf("expected 1 type error, got %v", errs)
	}
	if errs[0].Line != 4 {
		t.Fatalf("expected the error on line 4, got line %d", errs[0].Line)
	}
}

func TestCheckStringParseError(t *testing.T) {
	if _, err := lug.CheckString("local x: = 5", "bad.lua"); err == nil {
		t.Fatal("expected a parse error")
	}
}

func TestScriptTypeCheck(t *testing.T) {
	s, err := lug.Compile(`local n: number = "not one"`, "typed.lua")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	errs := s.TypeCheck()
	if len(errs) != 1 {
		t.Fatalf("expected 1 type error, got %v", errs)
	}

	// A script with type errors still runs: checking is advisory.
	env := lug.New()
	if _, runErr := s.Run(env); runErr != nil {
		t.Fatalf("annotated script must run unchanged: %v", runErr)
	}
}

func TestCheckFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "script.lua")
	if err := os.WriteFile(path, []byte(`local s: string = 42`), 0o644); err != nil {
		t.Fatal(err)
	}
	errs, err := lug.CheckFile(path)
	if err != nil {
		t.Fatalf("CheckFile: %v", err)
	}
	if len(errs) != 1 {
		t.Fatalf("expected 1 type error, got %v", errs)
	}
	if _, err := lug.CheckFile(filepath.Join(dir, "missing.lua")); err == nil {
		t.Fatal("expected a read error")
	}
}
