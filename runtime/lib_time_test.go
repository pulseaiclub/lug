package runtime

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestTimeNow(t *testing.T) {
	e := NewWithLibraries(installTime)
	call := func(name string, args ...Value) Value {
		return libStdCall(t, e, "time", name, args...)
	}

	// now() is seconds since the epoch with sub-second precision.
	before := float64(time.Now().UnixNano()) / 1e9
	now := call("now")
	after := float64(time.Now().UnixNano()) / 1e9
	if !now.IsNumber() || now.Num() < before || now.Num() > after {
		t.Fatalf("time.now() = %s, want seconds between %v and %v", ToString(now), before, after)
	}
	whole := now.Num() - math.Trunc(now.Num())
	if whole == 0 {
		t.Fatal("time.now() has no sub-second precision")
	}

	// now_ms() is whole Unix milliseconds.
	msBefore := time.Now().UnixMilli()
	ms := call("now_ms")
	msAfter := time.Now().UnixMilli()
	if !ms.IsNumber() || ms.Num() != math.Trunc(ms.Num()) || ms.Num() < float64(msBefore) || ms.Num() > float64(msAfter) {
		t.Fatalf("time.now_ms() = %s, want integer ms between %d and %d", ToString(ms), msBefore, msAfter)
	}
}

func TestTimeSleep(t *testing.T) {
	e := NewWithLibraries(installTime)
	call := func(name string, args ...Value) Value {
		return libStdCall(t, e, "time", name, args...)
	}

	// sleep(0.02) actually waits (>= 15ms tolerates scheduler slack) and
	// returns nothing.
	start := time.Now()
	rets := libStdCallN(t, e, "time", "sleep", Number(0.02))
	if took := time.Since(start); took < 15*time.Millisecond {
		t.Fatalf("sleep(0.02) returned after %v, want at least 15ms", took)
	}
	if len(rets) != 0 {
		t.Fatalf("sleep returned %d values, want none", len(rets))
	}

	// No argument and nil mean zero: return immediately with no values.
	if rets = libStdCallN(t, e, "time", "sleep"); len(rets) != 0 {
		t.Fatalf("sleep() returned %d values, want none", len(rets))
	}
	if rets = libStdCallN(t, e, "time", "sleep", Nil); len(rets) != 0 {
		t.Fatalf("sleep(nil) returned %d values, want none", len(rets))
	}

	// Out-of-range and non-number arguments.
	libStdErr(t, "bad argument #1 to 'sleep' (time out of range)", func() { call("sleep", Number(-1)) })
	libStdErr(t, "bad argument #1 to 'sleep' (time out of range)", func() { call("sleep", Number(math.NaN())) })
	libStdErr(t, "bad argument #1 to 'sleep' (time out of range)", func() { call("sleep", Number(math.Inf(1))) })
	libStdErr(t, "bad argument #1 to 'sleep' (number expected, got string)",
		func() { call("sleep", String("soon")) })

	// An already-cancelled context raises without sleeping.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	prev := e.SetContext(ctx)
	start = time.Now()
	libStdErr(t, "time.sleep: cancelled", func() { call("sleep", Number(60)) })
	libStdErr(t, "time.sleep: cancelled", func() { call("sleep", Number(0)) })
	if took := time.Since(start); took > time.Second {
		t.Fatalf("sleep on a cancelled context took %v, want an immediate error", took)
	}
	e.SetContext(prev)

	// A live context does not disturb the sleep; it is restored afterwards.
	live, stop := context.WithCancel(context.Background())
	defer stop()
	e.SetContext(live)
	start = time.Now()
	call("sleep", Number(0.01))
	if took := time.Since(start); took < 5*time.Millisecond {
		t.Fatalf("sleep(0.01) returned after %v, want at least 5ms", took)
	}
	e.SetContext(prev)
}
