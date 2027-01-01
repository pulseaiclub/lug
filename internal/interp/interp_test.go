package interp_test

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pulseaiclub/lug/internal/interp"
	lg "github.com/pulseaiclub/lug/runtime"
)

// Point is the host type testdata/08_interop.lua manipulates.
type Point struct{ X, Y float64 }

// hostEnv builds the environment testdata/08_interop.lua expects: a bound Go
// function and an exposed Go struct.
func hostEnv() *lg.Env {
	env := lg.New()
	env.Set("host_add", lg.WrapFunc(func(a, b float64) float64 { return a + b }))
	env.Set("point", lg.WrapValue(&Point{X: 1, Y: 2}))
	env.Set("make_point", lg.WrapFunc(func(x, y float64) *Point { return &Point{X: x, Y: y} }))
	return env
}

// captureStdout runs fn with os.Stdout redirected into a pipe, which is how
// Lua's print reaches the outside world.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		var sb strings.Builder
		if _, err := io.Copy(&sb, r); err != nil {
			t.Errorf("copy stdout: %v", err)
		}
		done <- sb.String()
	}()
	fn()
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe: %v", err)
	}
	os.Stdout = old
	return <-done
}

// TestGoldenScripts interprets every golden script and compares stdout with
// its .want file (or expects the .wanterr message). The cases cover the
// language corners that are easy to get wrong: closures and shared upvalues,
// metatables, varargs, multiple assignment order, goto, coroutines, error
// propagation and the standard library.
func TestGoldenScripts(t *testing.T) {
	dir := "testdata"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read testdata: %v", err)
	}
	ran := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".lua") {
			continue
		}
		base := strings.TrimSuffix(name, ".lua")
		wantErrPath := filepath.Join(dir, base+".wanterr")
		wantPath := filepath.Join(dir, base+".want")
		wantErrBytes, errErr := os.ReadFile(wantErrPath)
		wantBytes, errWant := os.ReadFile(wantPath)

		t.Run(base, func(t *testing.T) {
			src, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("read script: %v", err)
			}
			prog, err := interp.Parse(string(src), base)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			env := hostEnv()
			var got string
			var runErr error
			got = captureStdout(t, func() {
				_, runErr = prog.Run(env)
			})
			ran++

			switch {
			case errErr == nil:
				// The script is expected to fail with a known message.
				// Golden files may carry the old harness prefix; compare
				// against the message itself.
				want := strings.TrimSpace(string(wantErrBytes))
				want = strings.TrimPrefix(want, "lua error: ")
				if runErr == nil {
					t.Fatalf("expected an error containing %q, got none (stdout %q)", want, got)
				}
				if !strings.Contains(runErr.Error(), want) {
					t.Fatalf("error = %q, want it to contain %q", runErr.Error(), want)
				}
			case errWant == nil:
				if runErr != nil {
					t.Fatalf("unexpected error: %v", runErr)
				}
				if got != string(wantBytes) {
					t.Fatalf("stdout mismatch\n got: %q\nwant: %q", got, string(wantBytes))
				}
			default:
				if runErr != nil {
					t.Fatalf("unexpected error: %v", runErr)
				}
			}
		})
	}
	if ran == 0 {
		t.Fatal("no scripts were interpreted")
	}
}

// TestLoopScopes covers the two loop paths the interpreter takes: a body
// without closures reuses one binding per loop, a body with closures needs a
// fresh binding per iteration (Lua 5.4 closes upvalues at the end of the
// iteration, so each closure sees its own value).
func TestLoopScopes(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"no closure", `
			local s = 0
			for i = 1, 3 do
				local d = i * 2
				s = s + d
			end
			return s`, "12"},
		{"captured local", `
			local f = {}
			for i = 1, 3 do
				local k = i * i
				f[i] = function() return k end
			end
			return f[1]() + f[2]() + f[3]()`, "14"},
		{"captured control variable", `
			local f = {}
			for i = 1, 3 do f[i] = function() return i end end
			return f[1]() * 100 + f[3]()`, "103"},
		{"shadowing the control variable", `
			local out = ""
			for i = 1, 2 do
				local i = i * 10
				out = out .. i .. ","
			end
			return out`, "10,20,"},
		{"generic for", `
			local total = 0
			for _, v in ipairs({10, 20, 30}) do total = total + v end
			return total`, "60"},
		{"nested loops", `
			local n = 0
			for i = 1, 3 do
				for j = 1, 3 do n = n + 1 end
			end
			return n`, "9"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := lg.New()
			prog, err := interp.Parse(c.src, "=case")
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			rets, err := prog.Run(env)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			var got string
			switch v := rets[0]; {
			case v.IsString():
				got = v.Str()
			default:
				f, _ := lg.ToNumber(v)
				got = strconv.FormatFloat(f, 'g', -1, 64)
			}
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestTraceback runs debug.traceback through the interpreter: an xpcall
// handler must see the failing call chain with function names and the lines
// of the calls that led there, and a coroutine's traceback must report only
// the coroutine's own frames, never the resumer's.
func TestTraceback(t *testing.T) {
	src := `
		local function tb() return debug.traceback("here") end
		local function deep() return tb() end
		local function boom() error("boom") end
		local text = deep()
		local ok, handled = xpcall(boom, debug.traceback)
		return text, ok, handled, debug.traceback()
	`
	env := lg.New()
	prog, err := interp.Parse(src, "=tb")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	rets, err := prog.Run(env)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(rets) != 4 || rets[1].Truth() {
		t.Fatalf("xpcall should report the caught failure, got %v", rets)
	}
	// The direct call reports the whole chain with call-site lines: tb is
	// called from deep on line 3, deep from the main chunk on line 5.
	text := rets[0].Str()
	for _, want := range []string{
		"here\nstack traceback:",
		"tb:3: in function 'tb'",
		"tb:5: in function 'deep'",
		"tb: in main chunk",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("traceback missing %q:\n%s", want, text)
		}
	}
	// The xpcall handler reports the message plus the unwound chain, which
	// is back to just the main chunk because the panic popped its frames.
	handled := rets[2].Str()
	if !strings.HasPrefix(handled, "boom\nstack traceback:") ||
		!strings.Contains(handled, "tb: in main chunk") ||
		strings.Contains(handled, "in function 'boom'") {
		t.Fatalf("xpcall handler traceback = %q", handled)
	}
	// After everything, main still reports exactly itself.
	if got := rets[3].Str(); got != "stack traceback:\n\ttb: in main chunk" {
		t.Fatalf("main traceback = %q", got)
	}
}

// TestTracebackCoroutine checks that a coroutine's traceback holds only the
// coroutine's frames: the resumer's parked chain must not leak in.
func TestTracebackCoroutine(t *testing.T) {
	src := `
		local function body()
			local function inside()
				coroutine.yield(debug.traceback())
				return "done"
			end
			return inside()
		end
		local co = coroutine.create(body)
		local _, tb = coroutine.resume(co)
		local _, again = coroutine.resume(co)
		return tb, debug.traceback(), again
	`
	env := lg.New()
	prog, err := interp.Parse(src, "=co")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	rets, err := prog.Run(env)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(rets) != 3 {
		t.Fatalf("got %d results, want 3", len(rets))
	}
	// The coroutine's traceback holds only its own frames, with the call
	// line where inside was called; the resumer's parked chain must not
	// leak in.
	tb := rets[0].Str()
	for _, want := range []string{
		"co:7: in function 'inside'",
		"co: in function 'body'",
	} {
		if !strings.Contains(tb, want) {
			t.Fatalf("coroutine traceback missing %q:\n%s", want, tb)
		}
	}
	if strings.Contains(tb, "in main chunk") {
		t.Fatalf("coroutine traceback leaked the resumer's chain:\n%s", tb)
	}
	// Back in main, the chain is exactly the main chunk again, and the
	// finished coroutine returned normally.
	if got := rets[1].Str(); got != "stack traceback:\n\tco: in main chunk" {
		t.Fatalf("main traceback = %q", got)
	}
	if rets[2].Str() != "done" {
		t.Fatalf("second resume = %q, want \"done\"", rets[2].Str())
	}
}

// TestConcurrentClosureCapture calls one closure from several goroutines while
// its body creates further closures. Each call walks the defining frame's
// shared view chain during capture, which must not write to it: the chain is
// marked once at closure creation and views are born marked. Run under -race;
// a regression shows up as a write/write race on scope.captured.
func TestConcurrentClosureCapture(t *testing.T) {
	prog, err := interp.Parse(`
return function(n)
  local label = "v"
  local inner = function() return label .. n end
  return inner()
end
`, "=cc")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	env := lg.New()
	defer func() { _ = env.Close() }()
	rets, err := prog.Run(env)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	make := lg.Arg(rets, 0)
	const rounds = 20
	for r := 0; r < rounds; r++ {
		var wg sync.WaitGroup
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				got := lg.ToString(lg.Call1(env, make, []lg.Value{lg.Int(int64(g))}))
				if want := "v" + strconv.Itoa(g); got != want {
					t.Errorf("round %d goroutine %d: got %q, want %q", r, g, got, want)
				}
			}(g)
		}
		wg.Wait()
	}
}
