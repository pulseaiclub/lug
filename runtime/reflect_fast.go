package runtime

import "math"

// TryCallScalar calls a wrapped scalar Go function without constructing an
// argument or result slice. It returns false when fn is not one of the
// supported scalar adapters. For a supported function, conversion failures
// raise the same Lua error as the reflection path.
//
// n is the number of supplied arguments and must be 1 or 2. Fixed-arity
// functions still receive Nil for missing arguments and ignore extra ones.
func TryCallScalar(env *Env, fn Value, n int, a, b Value) (Value, bool) {
	c := fn.Closure()
	if c == nil || c.scalar == nil || (n != 1 && n != 2) {
		return Nil, false
	}
	if env != nil {
		env.CheckOpen()
	}
	if n < c.arity {
		b = Nil
	}
	return c.scalar(a, b), true
}

// Store the adapter on the closure, not in a global cache: rebinding a Go
// function must not retain the original host object or its environment.
func scalarClosure(name string, arity int, f func(Value, Value) Value) Value {
	v := NewClosure(func(_ *Env, args []Value) []Value {
		return []Value{f(Arg(args, 0), Arg(args, 1))}
	}, name)
	v.Closure().scalar, v.Closure().arity = f, arity
	return v
}

// Match callReflect: a final error is raised, never a second Lua result.
func checkedResult[T any](v T, err error) T {
	if err != nil {
		ErrorString(err.Error())
	}
	return v
}

func fastReflectFunc(fn any, name string) Value {
	switch f := fn.(type) {
	case func(Value) Value:
		return scalarClosure(name, 1, func(a, _ Value) Value { return f(a) })
	case func(Value, Value) Value:
		return scalarClosure(name, 2, f)
	case func(Value) (Value, error):
		return scalarClosure(name, 1, func(a, _ Value) Value { return checkedResult(f(a)) })
	case func(Value, Value) (Value, error):
		return scalarClosure(name, 2, func(a, b Value) Value { return checkedResult(f(a, b)) })
	case func(float64) (float64, error):
		return scalarClosure(name, 1, func(a, _ Value) Value { return Number(checkedResult(f(fastFloat(a, 0)))) })
	case func(float64, float64) (float64, error):
		return scalarClosure(name, 2, func(a, b Value) Value {
			return Number(checkedResult(f(fastFloat(a, 0), fastFloat(b, 1))))
		})
	case func(float64, float64) float64:
		return scalarClosure(name, 2, func(a, b Value) Value { return Number(f(fastFloat(a, 0), fastFloat(b, 1))) })
	case func(float64) float64:
		return scalarClosure(name, 1, func(a, _ Value) Value { return Number(f(fastFloat(a, 0))) })
	case func(int, int) int:
		return scalarClosure(name, 2, func(a, b Value) Value { return Number(float64(f(fastInt(a, 0), fastInt(b, 1)))) })
	case func(int) int:
		return scalarClosure(name, 1, func(a, _ Value) Value { return Number(float64(f(fastInt(a, 0)))) })
	case func(string, string) string:
		return scalarClosure(name, 2, func(a, b Value) Value { return String(f(fastString(a, 0), fastString(b, 1))) })
	case func(string) string:
		return scalarClosure(name, 1, func(a, _ Value) Value { return String(f(fastString(a, 0))) })
	case func(string):
		return NewClosure(func(_ *Env, args []Value) []Value {
			f(fastString(Arg(args, 0), 0))
			return nil
		}, name)
	case func(float32, float32) float32:
		return scalarClosure(name, 2, func(a, b Value) Value { return Number(float64(f(fastFloat32(a, 0), fastFloat32(b, 1)))) })
	case func(float32) float32:
		return scalarClosure(name, 1, func(a, _ Value) Value { return Number(float64(f(fastFloat32(a, 0)))) })
	case func(int64, int64) int64:
		return scalarClosure(name, 2, func(a, b Value) Value { return Int(f(fastInt64(a, 0), fastInt64(b, 1))) })
	case func(int64) int64:
		return scalarClosure(name, 1, func(a, _ Value) Value { return Int(f(fastInt64(a, 0))) })
	case func(bool, bool) bool:
		return scalarClosure(name, 2, func(a, b Value) Value { return Bool(f(fastBool(a, 0), fastBool(b, 1))) })
	case func(bool) bool:
		return scalarClosure(name, 1, func(a, _ Value) Value { return Bool(f(fastBool(a, 0))) })
	}
	return Nil
}

func fastFloat(v Value, argIdx int) float64 {
	return fastNumber(v, argIdx, "float64")
}

func fastFloat32(v Value, argIdx int) float32 {
	return float32(fastNumber(v, argIdx, "float32"))
}

func fastInt(v Value, argIdx int) int {
	return int(fastInteger(v, argIdx, "int"))
}

func fastInt64(v Value, argIdx int) int64 {
	return fastInteger(v, argIdx, "int64")
}

func fastNumber(v Value, argIdx int, expected string) float64 {
	if f, ok := ToNumber(v); ok {
		return f
	}
	Errorf("bad argument #%d (%s expected, got %s)", argIdx+1, expected, v.Type())
	return 0
}

func fastInteger(v Value, argIdx int, expected string) int64 {
	if f, ok := ToNumber(v); ok && f == math.Trunc(f) {
		return int64(f)
	}
	Errorf("bad argument #%d (%s expected, got %s)", argIdx+1, expected, v.Type())
	return 0
}

func fastString(v Value, argIdx int) string {
	switch v.kind {
	case KindString:
		return v.str
	case KindNumber:
		return NumToStr(v.num)
	}
	Errorf("bad argument #%d (string expected, got %s)", argIdx+1, v.Type())
	return ""
}

func fastBool(v Value, argIdx int) bool {
	if v.kind == KindBool {
		return v.BoolVal()
	}
	Errorf("bad argument #%d (bool expected, got %s)", argIdx+1, v.Type())
	return false
}
