package runtime

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestTryCallScalar(t *testing.T) {
	tests := []struct {
		name string
		fn   any
		args []Value
		want Value
	}{
		{"float2", func(a, b float64) float64 { return a + b }, []Value{Number(2), String("3")}, Number(5)},
		{"int1", func(a int) int { return a * 2 }, []Value{Number(4)}, Number(8)},
		{"string1", func(s string) string { return s + "!" }, []Value{Number(12)}, String("12!")},
		{"bool2", func(a, b bool) bool { return a && b }, []Value{True, False}, False},
		{"value", func(a Value) Value { return a }, []Value{True, False}, True},
		{"values", func(a, b Value) Value { return b }, []Value{True}, Nil},
		{"valueError", func(a Value) (Value, error) { return a, nil }, []Value{True}, True},
		{"valuesError", func(a, b Value) (Value, error) { return b, nil }, []Value{False, True}, True},
		{"floatError", func(a float64) (float64, error) { return a, nil }, []Value{String("3")}, Number(3)},
		{"floatsError", func(a, b float64) (float64, error) { return a + b, nil }, []Value{Number(2), String("3")}, Number(5)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fn := WrapFunc(tt.fn)
			b := Nil
			if len(tt.args) > 1 {
				b = tt.args[1]
			}
			got, ok := TryCallScalar(nil, fn, len(tt.args), tt.args[0], b)
			if !ok || !RawEqual(got, tt.want) {
				t.Fatalf("TryCallScalar() = %v, %v; want %v, true", got, ok, tt.want)
			}
			got = Call1(nil, fn, tt.args)
			if !RawEqual(got, tt.want) {
				t.Fatalf("Call1() = %v; want %v", got, tt.want)
			}
		})
	}
}

func TestTryCallScalarFallbackAndErrors(t *testing.T) {
	fn := WrapFunc(func(a, b float64) (float64, error) { return 0, errors.New("bad input") })
	failure := Protect(func() { TryCallScalar(nil, fn, 2, Number(1), Number(2)) })
	if failure == nil || failure.Error() != "bad input" {
		t.Fatalf("expected Lua error, got %v", failure)
	}
	pair := WrapFunc(func(a float64) (float64, float64) { return a, a })
	if _, ok := TryCallScalar(nil, pair, 1, Number(1), Nil); ok {
		t.Fatal("multi-result function unexpectedly used scalar path")
	}
	unsupported := WrapFunc(func(a []int) int { return len(a) })
	if _, ok := TryCallScalar(nil, unsupported, 1, Nil, Nil); ok {
		t.Fatal("unsupported function unexpectedly used scalar path")
	}
	bad := WrapFunc(func(a int) int { return a })
	err := Protect(func() { TryCallScalar(nil, bad, 1, String("x"), Nil) })
	if err == nil || !strings.Contains(err.Error(), "bad argument #1") {
		t.Fatalf("error = %v; want bad argument", err)
	}
}

func TestScalarErrorParity(t *testing.T) {
	for _, f := range []any{
		func(a float32) float32 { return a }, func(a bool) bool { return a },
		func(a, b int64) int64 { return a + b }, func(a, b string) string { return a + b },
	} {
		rv := reflect.ValueOf(f)
		fn := WrapFunc(f)
		for _, args := range [][]Value{{Nil}, {Number(1)}, {Number(1), True}} {
			want := Protect(func() { callReflect(nil, rv.Type(), rv.Call, args) })
			got := Protect(func() { TryCallScalar(nil, fn, len(args), args[0], Arg(args, 1)) })
			if (want == nil) != (got == nil) || want != nil && want.Error() != got.Error() {
				t.Errorf("%T(%v): got %v, want %v", f, args, got, want)
			}
		}
	}
}

func TestTryCallScalarClosedEnv(t *testing.T) {
	env := NewCore()
	fn := WrapFunc(func(a float64) float64 { return a })
	_ = env.Close()
	err := Protect(func() { TryCallScalar(env, fn, 1, Number(1), Nil) })
	if err == nil || err.Error() != "lug: environment is closed" {
		t.Fatalf("error = %v; want closed environment error", err)
	}
}
