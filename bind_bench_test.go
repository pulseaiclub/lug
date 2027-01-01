package lug_test

import (
	"testing"

	"github.com/pulseaiclub/lug"
)

func BenchmarkGoBind(b *testing.B) {
	benchAdd(b, func(a, b float64) float64 { return a + b })
}

func BenchmarkGoBindValue(b *testing.B) {
	benchAdd(b, func(a, b lug.Value) lug.Value { return lug.Number(a.Num() + b.Num()) })
}

func BenchmarkGoBindError(b *testing.B) {
	benchAdd(b, func(a, b float64) (float64, error) { return a + b, nil })
}

func benchAdd(b *testing.B, add any) {
	env := lug.NewCore()
	defer func() { _ = env.Close() }()
	lug.Bind(env, "add", add)
	s, err := lug.Compile(`
		local sum = 0
		for i = 1, 10000 do sum = add(sum, i) end
		return sum`, "=bind")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		out, err := s.Run(env)
		if err != nil || len(out) != 1 || out[0].Num() != 50005000 {
			b.Fatalf("got %v, %v", out, err)
		}
	}
}
