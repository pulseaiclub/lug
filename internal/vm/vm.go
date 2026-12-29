// Package vm executes typed IR chunks.
package vm

import (
	"github.com/pulseaiclub/lug/internal/ir"
	lg "github.com/pulseaiclub/lug/runtime"
)

const maxDepth = 20000

type cell struct{ v lg.Value }
type closure struct {
	proto    *ir.Chunk
	captures []*cell
	defEnv   *lg.Env
}

type state struct {
	env      *lg.Env
	proto    *ir.Chunk
	slots    []*cell
	captures []*cell
	args     []lg.Value
}

// Chunk returns a reusable runtime function adapter for c.
func Chunk(c *ir.Chunk) lg.Fn {
	return func(env *lg.Env, args []lg.Value) []lg.Value { return invoke(c, env, args, nil, true) }
}

func invoke(c *ir.Chunk, env *lg.Env, args []lg.Value, captures []*cell, top bool) []lg.Value {
	if env != nil {
		env.CheckOpen()
		n, leave := env.EnterDepth()
		defer leave()
		if n > maxDepth {
			lg.Errorf("%s: stack overflow (typed call depth exceeds %d)", c.Source, maxDepth)
		}
	}
	var tok lg.FrameToken
	if env != nil {
		if top {
			tok = env.PushChunkToken(c.Source)
		} else {
			tok = env.PushFrameToken(c.Source, c.Name)
		}
		defer env.PopFrameToken(tok)
	}
	s := &state{env: env, proto: c, captures: captures, args: args, slots: make([]*cell, c.Slots)}
	for i := range s.slots {
		s.slots[i] = &cell{}
		if i < s.proto.Params {
			s.slots[i].v = lg.Arg(args, i)
		}
	}
	return execute(s)
}
func (s *state) local(i int) *cell   { return s.slots[i] }
func (s *state) capture(i int) *cell { return s.captures[i] }

func execute(s *state) []lg.Value {
	r := make([]lg.Value, s.proto.Regs)
	packs := make([][]lg.Value, s.proto.Regs+len(s.proto.Code)+1)
	for pc := 0; pc < len(s.proto.Code); pc++ {
		in := s.proto.Code[pc]
		switch in.Op {
		case ir.OpConst:
			r[in.Dst] = in.Value
		case ir.OpLoadLocal:
			r[in.Dst] = s.local(in.A).v
		case ir.OpStoreLocal:
			s.local(in.A).v = r[in.B]
		case ir.OpLoadCapture:
			r[in.Dst] = s.capture(in.A).v
		case ir.OpStoreCapture:
			s.capture(in.A).v = r[in.B]
		case ir.OpMove:
			r[in.Dst] = r[in.A]
		case ir.OpClearLocal:
			s.local(in.A).v = lg.Nil
		case ir.OpBindLocal:
			v := lg.Nil
			if in.B >= 0 {
				v = r[in.B]
			}
			s.slots[in.A] = &cell{v: v}
		case ir.OpToNumber:
			n, ok := lg.ToNumber(r[in.A])
			if !ok {
				lg.Errorf("bad 'for' %s (number expected, got %s)", in.Name, r[in.A].Type())
			}
			r[in.Dst] = lg.Number(n)
		case ir.OpNumForCheck:
			v, limit, step := r[in.A], r[in.B], r[in.C]
			vn, vok := lg.ToNumber(v)
			ln, lok := lg.ToNumber(limit)
			sn, sok := lg.ToNumber(step)
			if !vok || !lok || !sok {
				lg.Errorf("bad 'for' bound (number expected)")
			}
			if sn == 0 {
				lg.ErrorString("'for' step is zero")
			}
			if (sn > 0 && vn > ln) || (sn < 0 && vn < ln) {
				pc = in.Target - 1
			}
		case ir.OpNumForNext:
			vn, vok := lg.ToNumber(r[in.A])
			sn, sok := lg.ToNumber(r[in.B])
			if !vok || !sok {
				lg.Errorf("bad 'for' bound (number expected)")
			}
			r[in.A] = lg.Number(vn + sn)
		case ir.OpJumpIfNil:
			if r[in.A].IsNil() {
				pc = in.Target - 1
			}
		case ir.OpLoadGlobal:
			if s.env == nil {
				r[in.Dst] = lg.Nil
			} else {
				r[in.Dst] = s.env.Get(in.Name)
			}
		case ir.OpStoreGlobal:
			if s.env != nil {
				s.env.Set(in.Name, r[in.A])
			}
		case ir.OpIndex:
			r[in.Dst] = lg.Index(s.env, r[in.A], r[in.B])
		case ir.OpSetIndex:
			lg.SetIndex(s.env, r[in.A], r[in.B], r[in.C])
		case ir.OpTable:
			t := lg.TableVal(lg.NewTable())
			for _, f := range in.Fields {
				if f.Pack >= 0 {
					lg.ExtendArray(t.Table(), packs[f.Pack], f.Index)
				} else {
					key := lg.Number(float64(f.Index))
					if f.Key >= 0 {
						key = r[f.Key]
					}
					lg.SetIndex(s.env, t, key, r[f.Value])
				}
			}
			r[in.Dst] = t
		case ir.OpClosure:
			cs := make([]*cell, len(in.Proto.Captures))
			for i, c := range in.Proto.Captures {
				if c.Slot >= 0 {
					cs[i] = s.local(c.Slot)
				} else {
					cs[i] = s.capture(c.Parent)
				}
			}
			cl := &closure{proto: in.Proto, captures: cs, defEnv: s.env}
			r[in.Dst] = lg.NewClosure(func(env *lg.Env, args []lg.Value) []lg.Value {
				if env == nil {
					env = cl.defEnv
				}
				return invoke(cl.proto, env, args, cl.captures, false)
			}, in.Proto.Name)
		case ir.OpVararg:
			packs[in.Dst] = append([]lg.Value(nil), lg.Tail(s.args, s.proto.Params)...)
			r[in.Dst] = lg.Pick(packs[in.Dst], 0)
		case ir.OpPack:
			out := make([]lg.Value, 0, len(in.Args))
			for i, a := range in.Args {
				if in.Expand && i == len(in.Args)-1 {
					out = append(out, packs[a]...)
				} else {
					out = append(out, r[a])
				}
			}
			packs[in.Dst] = out
		case ir.OpPick:
			r[in.Dst] = lg.Pick(packs[in.A], in.B)
		case ir.OpJump:
			pc = in.Target - 1
		case ir.OpJumpIfFalse:
			if !lg.Truth(r[in.A]) {
				pc = in.Target - 1
			}
		case ir.OpJumpIfTrue:
			if lg.Truth(r[in.A]) {
				pc = in.Target - 1
			}
		case ir.OpUnary:
			r[in.Dst] = unary(s.env, in.Unary, r[in.A])
		case ir.OpBinary:
			r[in.Dst] = binary(s.env, in.Binary, r[in.A], r[in.B])
		case ir.OpCall:
			args := packs[in.Pack]
			if s.env != nil {
				s.env.SetCallLine(in.Line)
			}
			vals := lg.Call(s.env, r[in.A], args)
			packs[in.Dst] = vals
			r[in.Dst] = lg.Pick(vals, 0)
		case ir.OpReturn:
			if in.A < 0 {
				return nil
			}
			return packs[in.A]
		}
	}
	return nil
}
func unary(env *lg.Env, op int, v lg.Value) lg.Value {
	switch op {
	case 0:
		return lg.Unm(env, v)
	case 1:
		return lg.Bool(!lg.Truth(v))
	case 2:
		return lg.Len(env, v)
	case 3:
		return lg.BitNot(env, v)
	}
	lg.Errorf("unsupported unary operator")
	return lg.Nil
}
func binary(env *lg.Env, op int, a, b lg.Value) lg.Value {
	switch op {
	case 0:
		if !lg.Truth(a) {
			return a
		}
		return b
	case 1:
		if lg.Truth(a) {
			return a
		}
		return b
	case 2:
		return lg.Bool(lg.LT(env, a, b))
	case 3:
		return lg.Bool(lg.LT(env, b, a))
	case 4:
		return lg.Bool(lg.LE(env, a, b))
	case 5:
		return lg.Bool(lg.LE(env, b, a))
	case 6:
		return lg.Bool(!lg.EQ(env, a, b))
	case 7:
		return lg.Bool(lg.EQ(env, a, b))
	case 8:
		return lg.BitOr(env, a, b)
	case 9:
		return lg.BitXor(env, a, b)
	case 10:
		return lg.BitAnd(env, a, b)
	case 11:
		return lg.Shl(env, a, b)
	case 12:
		return lg.Shr(env, a, b)
	case 13:
		return lg.Concat(env, a, b)
	case 14:
		return lg.Add(env, a, b)
	case 15:
		return lg.Sub(env, a, b)
	case 16:
		return lg.Mul(env, a, b)
	case 17:
		return lg.Div(env, a, b)
	case 18:
		return lg.IDiv(env, a, b)
	case 19:
		return lg.Mod(env, a, b)
	case 20:
		return lg.Pow(env, a, b)
	}
	lg.Errorf("unsupported binary operator")
	return lg.Nil
}
