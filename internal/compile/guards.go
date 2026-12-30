package compile

import (
	"github.com/pulseaiclub/lug/internal/ast"
	"github.com/pulseaiclub/lug/internal/ir"
	"github.com/pulseaiclub/lug/internal/types"
	lg "github.com/pulseaiclub/lug/runtime"
)

// A boundary check tests the outer runtime kind. Record shape, function
// signatures, literals and generic constraints are checked statically.
func kindMask(t *types.Type) ir.KindMask {
	if t == nil {
		return 0
	}
	switch t.Kind {
	case types.KNil:
		return 1 << lg.KindNil
	case types.KNumber:
		return 1 << lg.KindNumber
	case types.KString, types.KStrSingleton:
		return 1 << lg.KindString
	case types.KBoolean, types.KBoolSingleton:
		return 1 << lg.KindBool
	case types.KThread:
		return 1 << lg.KindThread
	case types.KTable:
		return 1 << lg.KindTable
	case types.KFunction:
		return 1 << lg.KindFunction
	case types.KVariadic:
		return kindMask(t.Elem)
	case types.KUnion:
		var mask ir.KindMask
		for _, p := range t.Parts {
			part := kindMask(p)
			if part == 0 {
				return 0
			}
			mask |= part
		}
		return mask
	}
	return 0
}

func (b *builder) annotation(a ast.Type) ir.KindMask {
	if a == nil {
		return 0
	}
	return kindMask(b.info.Annotations[a].Deref())
}

func (b *builder) masks(annos []ast.Type) []ir.KindMask {
	out := make([]ir.KindMask, len(annos))
	for i, a := range annos {
		out[i] = b.annotation(a)
	}
	return out
}

// A sealed record can originate in Go or be mutated through an untyped
// alias. Check known field accesses, without traversing the entire table.
func (b *builder) fieldMask(x *ast.IndexExpr) ir.KindMask {
	obj := b.info.ExprTypes[x.Obj]
	obj = obj.Deref()
	if obj.Kind == types.KUnion {
		for _, part := range obj.Parts {
			if !part.Deref().Sealed {
				return 0
			}
		}
	} else if !obj.Sealed {
		return 0
	}
	return kindMask(b.info.ExprTypes[x].Deref())
}

func (b *builder) guard(mask ir.KindMask, reg, line int) {
	if mask != 0 {
		b.emit(ir.Instr{Op: ir.OpGuard, A: reg, Mask: mask, Line: line})
	}
}
