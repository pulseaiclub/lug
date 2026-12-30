package interp_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pulseaiclub/lug/internal/compile"
	"github.com/pulseaiclub/lug/internal/interp"
	"github.com/pulseaiclub/lug/internal/parser"
	"github.com/pulseaiclub/lug/internal/vm"
	lg "github.com/pulseaiclub/lug/runtime"
)

type executionResult struct {
	stdout string
	err    string
}

func runAST(t *testing.T, source, name string) executionResult {
	t.Helper()
	prog, err := interp.Parse(source, name)
	if err != nil {
		t.Fatalf("AST parse: %v", err)
	}
	var runErr error
	stdout := captureStdout(t, func() {
		_, runErr = prog.Run(hostEnv())
	})
	result := executionResult{stdout: stdout}
	if runErr != nil {
		result.err = runErr.Error()
	}
	return result
}

func runVM(t *testing.T, source, name string) (executionResult, error) {
	t.Helper()
	file, err := parser.Parse([]byte(source), name)
	if err != nil {
		t.Fatalf("typed parse: %v", err)
	}
	chunk, err := compile.Compile(file, name)
	if err != nil {
		return executionResult{}, err
	}
	fn := vm.Chunk(chunk)
	var runErr *lg.LuaError
	stdout := captureStdout(t, func() {
		runErr = lg.Protect(func() { fn(hostEnv(), nil) })
	})
	result := executionResult{stdout: stdout}
	if runErr != nil {
		result.err = runErr.Error()
	}
	return result, nil
}

func compareExecution(t *testing.T, ast, typed executionResult) {
	t.Helper()
	if typed.stdout != ast.stdout {
		t.Fatalf("VM stdout differs from AST\n VM: %q\nAST: %q", typed.stdout, ast.stdout)
	}
	if typed.err != ast.err {
		t.Fatalf("VM error differs from AST\n VM: %q\nAST: %q", typed.err, ast.err)
	}
}

// TestVMGoldenScripts runs every golden source through the typed compiler and
// VM, then compares the result with the existing AST interpreter oracle.
func TestVMGoldenScripts(t *testing.T) {
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatalf("read testdata: %v", err)
	}
	ran := 0
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".lua") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".lua")
		t.Run(name, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join("testdata", entry.Name()))
			if err != nil {
				t.Fatalf("read script: %v", err)
			}
			ast := runAST(t, string(source), name)
			typed, compileErr := runVM(t, string(source), name)
			if name == "09_crash" {
				var typeErr *compile.TypeErrors
				if !errors.As(compileErr, &typeErr) {
					t.Fatalf("typed compile error = %v, want *compile.TypeErrors", compileErr)
				}
				const wantDiagnostic = "attempt to index a value of type 'nil'"
				if !strings.Contains(compileErr.Error(), wantDiagnostic) {
					t.Fatalf("typed compile error = %q, want it to contain %q", compileErr, wantDiagnostic)
				}
				return
			}
			if compileErr != nil {
				t.Fatalf("typed compile: %v", compileErr)
			}
			compareExecution(t, ast, typed)

			wantErrBytes, errErr := os.ReadFile(filepath.Join("testdata", name+".wanterr"))
			wantBytes, errWant := os.ReadFile(filepath.Join("testdata", name+".want"))
			switch {
			case errErr == nil:
				want := strings.TrimPrefix(strings.TrimSpace(string(wantErrBytes)), "lua error: ")
				if typed.err == "" || !strings.Contains(typed.err, want) {
					t.Fatalf("VM error = %q, want it to contain %q", typed.err, want)
				}
			case errWant == nil:
				if typed.err != "" {
					t.Fatalf("unexpected VM error: %s", typed.err)
				}
				if typed.stdout != string(wantBytes) {
					t.Fatalf("VM stdout mismatch\n got: %q\nwant: %q", typed.stdout, string(wantBytes))
				}
			}
		})
		ran++
	}
	if ran == 0 {
		t.Fatal("no scripts were compiled for the VM")
	}
}

// TestVMFocusedParity keeps small probes for semantics that are easy for a
// register VM to get wrong. They intentionally use the AST result as oracle.
func TestVMFocusedParity(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"goto scope reopening", `
			local n = 0
			::again::
			n = n + 1
			if n < 2 then goto again end
			print(n)`},
		{"nested label shadows outer goto", `
			local x = 0
			::L::
			x = x + 1
			if x < 2 then goto L end
			do ::L:: end
			print(x)`},
		{"repeat condition locals", `
			local n = 0
			repeat
				local next = n + 1
				n = next
			until next >= 2
			print(n)`},
		{"captured loop variables", `
			local f = {}
			for i = 1, 3 do f[i] = function() return i end end
			print(f[1](), f[2](), f[3]())`},
		{"traceback", `
			local function inner() return debug.traceback("here") end
			local function outer() return inner() end
			print(outer())`},
		{"coroutine traceback", `
			local function body()
				coroutine.yield(debug.traceback())
			end
			local co = coroutine.create(body)
			local ok, trace = coroutine.resume(co)
			print(ok, trace)`},
		{"varargs and multiple returns", `
			local function many(...) return ... end
			local a, b, c = many(1, 2, 3)
			print(a, b, c)`},
		{"metatable", `
			local mt = {__index = function(_, key) return key .. "!" end}
			local object = setmetatable({}, mt)
			print(object.answer)`},
		{"host callback", `print(host_add(2, 3))`},
		{"assignment ordering", `
			local t = {1, 2}
			local i = 1
			i, t[i] = 2, 99
			print(i, t[1], t[2])`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ast := runAST(t, tc.src, "="+tc.name)
			typed, compileErr := runVM(t, tc.src, "="+tc.name)
			if compileErr != nil {
				t.Fatalf("typed compile: %v", compileErr)
			}
			compareExecution(t, ast, typed)
		})
	}
}

func TestVMRuntimeErrorProtection(t *testing.T) {
	src := `return unknown_function()`
	ast := runAST(t, src, "=vm-error")
	typed, compileErr := runVM(t, src, "=vm-error")
	if compileErr != nil {
		t.Fatalf("typed compile: %v", compileErr)
	}
	compareExecution(t, ast, typed)
	if typed.err == "" {
		t.Fatal("typed VM did not report the protected runtime error")
	}
}
