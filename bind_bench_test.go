package lug_test

import (
	"testing"

	"github.com/pulseaiclub/lug"
)

func BenchmarkGoBind(b *testing.B) {
	env := lug.NewCore()
	defer env.Close()
	lug.Bind(env, "add", func(a, b float64) float64 { return a + b })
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
