// Package ir defines the small typed-path intermediate representation.
package ir

import "github.com/pulseaiclub/lug/runtime"

// KindMask encodes a union of runtime kinds. Zero denotes a dynamic value.
type KindMask uint16

// Op is one instruction in a typed chunk.
type Op uint8

const (
	OpConst Op = iota
	OpLoadLocal
	OpStoreLocal // Update the existing cell in slot A from register B.
	OpLoadGlobal
	OpStoreGlobal
	OpIndex
	OpSetIndex
	OpUnary
	OpBinary
	OpCall
	OpReturn // A is a register, a pack if Expand, or -1 for no values.
	OpJump
	OpJumpIfFalse
	OpJumpIfTrue
	OpTable
	OpClosure
	OpVararg
	OpPick
	OpPack
	OpLoadCapture
	OpStoreCapture
	OpMove
	OpNumber    // Numeric binary operation with guarded float64 operands.
	OpGuard     // Check the value in A against Mask.
	OpCallFixed // One or two scalar arguments, no expansion.
	OpToNumber
	OpNumForCheck
	OpNumForNext
	OpJumpIfNil
	OpBindLocal // Give slot A a fresh cell initialized from register B (nil if B < 0).
)

// Capture describes one lexical capture in a prototype. Exactly one of Slot
// and Parent is non-negative. Parent refers to a capture in the immediately
// enclosing prototype.
type Capture struct {
	Name   string
	Slot   int
	Parent int
	Mask   KindMask
}

// TableField describes one field written by an OpTable instruction. Key < 0
// denotes an array field. Pack >= 0 denotes a multi-value array field and is
// used only for the final unkeyed field.
type TableField struct {
	Key   int
	Value int
	Pack  int
	Index int
}

// Instr is an immutable instruction. Registers and slots are indexes in the
// invocation-local arrays owned by the VM.
type Instr struct {
	Op     Op
	Mask   KindMask
	Line   int
	Dst    int
	A      int
	B      int
	C      int
	Target int
	Value  runtime.Value
	Name   string
	Unary  int
	Binary int
	Args   []int
	Pack   int // argument pack for OpCall
	Expand bool
	Fields []TableField
	Proto  *Chunk
}

// Chunk is an immutable function prototype. Nested prototypes are referenced
// by OpClosure instructions. It contains no invocation state and can be
// invoked concurrently.
type Chunk struct {
	Source           string
	Name             string
	Regs             int
	Slots            int
	Captured         []bool     // indexed by local slot; only these bindings need heap cells
	SlotTypes        []KindMask // includes the fixed parameters at the start
	Returns          []KindMask
	ArgTail, RetTail KindMask
	Params           int
	Vararg           bool
	Captures         []Capture
	Code             []Instr
}
