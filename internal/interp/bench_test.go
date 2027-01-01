package interp_test

import (
	"testing"

	"github.com/pulseaiclub/lug/internal/compile"
	"github.com/pulseaiclub/lug/internal/interp"
	"github.com/pulseaiclub/lug/internal/parser"
	"github.com/pulseaiclub/lug/internal/vm"
	lg "github.com/pulseaiclub/lug/runtime"
)

const (
	fibSrc = `
local function fib(k)
    if k < 2 then return k end
    return fib(k - 1) + fib(k - 2)
end
return fib(24)
`
	loopSrc = `
local function sumloop(n)
    local sum = 0
    for i = 1, n do sum = sum + i % 7 end
    return sum
end
return sumloop(100000)
`
)

func benchChunks(b *testing.B, src, name string) (lg.Fn, lg.Fn) {
	b.Helper()
	file, err := parser.Parse([]byte(src), name)
	if err != nil {
		b.Fatalf("parse: %v", err)
	}
	astFn := interp.Compile(file, name).Chunk()
	typedChunk, err := compile.Compile(file, name)
	if err != nil {
		b.Fatalf("typed compile: %v", err)
	}
	return astFn, vm.Chunk(typedChunk)
}

func benchmarkPair(b *testing.B, src, name string) {
	b.Helper()
	astFn, vmFn := benchChunks(b, src, name)
	for _, tc := range []struct {
		name string
		fn   lg.Fn
	}{
		{name: "AST", fn: astFn},
		{name: "VM", fn: vmFn},
	} {
		b.Run(tc.name, func(b *testing.B) {
			env := lg.New()
			defer func() { _ = env.Close() }()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tc.fn(env, nil)
			}
		})
	}
}

// BenchmarkFib compares the call-heavy case. It measures dispatch overhead
// more than arithmetic.
func BenchmarkFib(b *testing.B) {
	benchmarkPair(b, fibSrc, "=fib")
}

// BenchmarkLoop compares the arithmetic case: 100k iterations of a numeric
// for loop with one local and a modulo.
func BenchmarkLoop(b *testing.B) {
	benchmarkPair(b, loopSrc, "=loop")
}

func BenchmarkLocalCall(b *testing.B) {
	benchmarkPair(b, `
		local function add(a: number, b: number): number return a + b end
		local sum = 0
		for i = 1, 10000 do sum = add(sum, i) end
		return sum`, "=local-call")
}
