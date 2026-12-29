package lug_test

// Tests for the type-checking API: checking never runs the script, and
// unannotated code produces no errors.

import (
	"errors"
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
	_, err := lug.Compile(`local n: number = "not one"`, "typed.lua")
	var typedErr *lug.TypedCompileError
	if !errors.As(err, &typedErr) {
		t.Fatalf("error = %v, want TypedCompileError", err)
	}
	if len(typedErr.Errors) != 1 {
		t.Fatalf("expected 1 type error, got %v", typedErr.Errors)
	}

	// CheckString remains independent from strict compilation and reports the
	// diagnostics without constructing an executable Script.
	errs, checkErr := lug.CheckString(`local n: number = "not one"`, "typed.lua")
	if checkErr != nil || len(errs) != 1 {
		t.Fatalf("CheckString = %v, %v; want one type error", errs, checkErr)
	}

	// The explicit compatibility route still provides the unchecked AST oracle.
	s, err := lug.CompileUnchecked(`local n: number = "not one"`, "typed.lua")
	if err != nil {
		t.Fatalf("CompileUnchecked: %v", err)
	}
	if _, runErr := s.Run(lug.New()); runErr != nil {
		t.Fatalf("unchecked script must run: %v", runErr)
	}
}

func TestTypedCompileErrorFormatsAllDiagnostics(t *testing.T) {
	_, err := lug.Compile(`
		local first: number = "wrong"
		local second: string = 42
	`, "multi-error.lua")
	var typedErr *lug.TypedCompileError
	if !errors.As(err, &typedErr) {
		t.Fatalf("error = %v, want TypedCompileError", err)
	}
	if len(typedErr.Errors) != 2 {
		t.Fatalf("expected 2 type errors, got %v", typedErr.Errors)
	}
	want := "lug: typed compilation failed: " + typedErr.Errors[0].Error() + "; " + typedErr.Errors[1].Error()
	if got := typedErr.Error(); got != want {
		t.Fatalf("TypedCompileError.Error() = %q, want %q", got, want)
	}
	if first, second := typedErr.Errors[0].Line, typedErr.Errors[1].Line; first >= second {
		t.Fatalf("diagnostics are not in source order: %v", typedErr.Errors)
	}
}

func TestStrictCompileBuiltinSignatures(t *testing.T) {
	if _, err := lug.Compile(`
		local packed = string.pack(">I2s1", 42, "lug")
		local value, name, position = string.unpack(">I2s1", packed)
		assert(os.rename("from", "to"))
		assert(os.remove("file"))
	`, "builtin-signatures.lua"); err != nil {
		t.Fatalf("strict compile rejected runtime-valid builtins: %v", err)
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
