package runtime

import (
	"math"
	"time"
)

// installTime registers the "time" library: Unix timestamps with sub-second
// precision and a cancellable sleep. Like the http library, sleep follows the
// Env's context (Env.SetContext), so cancelling it aborts the wait.
func installTime(e *Env) {
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "time."+name)) }

	reg("now", func(env *Env, args []Value) []Value {
		return []Value{Number(float64(time.Now().UnixNano()) / 1e9)}
	})

	reg("now_ms", func(env *Env, args []Value) []Value {
		return []Value{Int(time.Now().UnixMilli())}
	})

	reg("sleep", func(env *Env, args []Value) []Value {
		var sec float64
		if Arg(args, 0).IsNil() {
			sec = 0
		} else {
			sec = mathNum("sleep", args, 0)
			if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 {
				Errorf("bad argument #1 to 'sleep' (time out of range)")
			}
		}
		ctx := env.Context()
		done := env.Done()
		if ctx.Err() != nil {
			ErrorString("time.sleep: cancelled")
		}
		select {
		case <-done:
			ErrorString("time.sleep: cancelled")
		default:
		}
		d := time.Duration(sec * float64(time.Second))
		if d < 0 { // finite and >= 0: sec exceeded int64 nanoseconds (~292 years)
			d = math.MaxInt64
		}
		if d == 0 {
			return nil
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			ErrorString("time.sleep: cancelled")
		case <-done:
			ErrorString("time.sleep: cancelled")
		}
		return nil
	})

	e.Set("time", TableVal(lib))
}
