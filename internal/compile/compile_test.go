package compile_test

import (
	"testing"

	"github.com/pulseaiclub/lug/internal/compile"
	"github.com/pulseaiclub/lug/internal/ir"
	"github.com/pulseaiclub/lug/internal/parser"
)

func TestTypedLowering(t *testing.T) {
	file, err := parser.Parse([]byte(`
		type Scalar = number
		local function sum(x: Scalar, dynamic: any)
			local n = 0
			for i = 1, x do n = n + i % 7 end
			return n, dynamic + x
		end`), "=ir")
	if err != nil {
		t.Fatal(err)
	}
	chunk, err := compile.Compile(file, "=ir")
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range chunk.Code {
		if in.Op != ir.OpClosure {
			continue
		}
		counts := map[ir.Op]int{}
		for _, instr := range in.Proto.Code {
			counts[instr.Op]++
		}
		if counts[ir.OpNumber] != 2 || counts[ir.OpBinary] != 1 || counts[ir.OpBindLocal] != 0 || counts[ir.OpPack] != 1 {
			t.Fatalf("expected two numeric operations, one dynamic operation, no cells and only a return pack: %v", counts)
		}
		return
	}
	t.Fatal("no function prototype")
}
