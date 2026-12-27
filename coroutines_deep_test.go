package lug_test

import (
	"testing"

	"github.com/pulseaiclub/lug"
)

// TestCoroutinesDeepAndCrossBoundary exercises the yield paths that are easy
// to break: across nested interpreted calls, through pcall, and from a host
// (Go) function called by the coroutine body. Yield suspends the body's
// goroutine wherever it is; resume hands values back into the same stack.
func TestCoroutinesDeepAndCrossBoundary(t *testing.T) {
	env := lug.New()
	// A Go function the coroutine body calls: it yields from Go, crossing
	// the Go stack frame, and returns the next resume's first argument.
	lug.Bind(env, "go_yield", func() string {
		rets, err := lug.DoString(env, `return coroutine.yield("from-go-fn")`)
		if err != nil {
			return "err:" + err.Error()
		}
		return lug.Get[string](rets, 0)
	})

	rets, err := lug.DoString(env, `
		local co = coroutine.create(function()
			local function deep(n)
				if n == 0 then return coroutine.yield("deep") end
				return deep(n - 1)
			end
			return deep(5)
		end)
		local ok1, v1 = coroutine.resume(co)
		local ok2, v2 = coroutine.resume(co, "back")
		return ok1, v1, ok2, v2
	`)
	if err != nil {
		t.Fatal(err)
	}
	if rets[0] != lug.True {
		t.Fatalf("first resume ok = %v", rets[0])
	}
	if got, _ := lug.GetOK[string](rets, 1); got != "deep" {
		t.Fatalf("first resume yielded %v", rets[1])
	}
	if rets[2] != lug.True {
		t.Fatalf("second resume ok = %v", rets[2])
	}
	if got, _ := lug.GetOK[string](rets, 3); got != "back" {
		t.Fatalf("second resume yielded %v", rets[3])
	}

	// pcall inside the body: yield suspends through it, and the resume's
	// arguments arrive as the yield's results.
	rets, err = lug.DoString(env, `
		local co = coroutine.create(function()
			local ok, msg = pcall(function() return coroutine.yield("from-pcall") end)
			return "got:" .. tostring(msg)
		end)
		local _, first = coroutine.resume(co)
		local ok2, second = coroutine.resume(co)
		return first, ok2, second
	`)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := lug.GetOK[string](rets, 0); got != "from-pcall" {
		t.Fatalf("pcall yield returned %v", rets[0])
	}
	if rets[1] != lug.True {
		t.Fatalf("resume after pcall yield ok = %v", rets[1])
	}
	if got, _ := lug.GetOK[string](rets, 2); got != "got:nil" {
		t.Fatalf("resumed-with = %v", rets[2])
	}

	// A host Go function yields: the whole body goroutine parks on it.
	rets, err = lug.DoString(env, `
		local co = coroutine.create(function() return go_yield() end)
		local ok1, v1 = coroutine.resume(co)
		local ok2, v2 = coroutine.resume(co, "back-again")
		return ok1, v1, ok2, v2
	`)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := lug.GetOK[string](rets, 1); got != "from-go-fn" {
		t.Fatalf("go-fn yield returned %v", rets[1])
	}
	if got, _ := lug.GetOK[string](rets, 3); got != "back-again" {
		t.Fatalf("go-fn yield received %v", rets[3])
	}
}
