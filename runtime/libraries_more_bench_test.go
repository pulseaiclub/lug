package runtime

import (
	"runtime"
	"strings"
	"testing"
)

func BenchmarkLibraryTableShift(b *testing.B) {
	e := NewWithLibraries(TableLibrary)
	lib := e.Get("table").Table()
	insert, remove := lib.Get(String("insert")), lib.Get(String("remove"))
	t := NewTableCap(4097, 0)
	for i := range 4096 {
		t.Set(Int(int64(i+1)), Int(int64(i)))
	}
	args := []Value{TableVal(t), Int(1), Int(-1)}
	b.ReportAllocs()
	for b.Loop() {
		Call(e, insert, args)
		Call1(e, remove, args[:2])
	}
}

func BenchmarkLibraryTableSort(b *testing.B) {
	e := NewWithLibraries(TableLibrary)
	fn := e.Get("table").Table().Get(String("sort"))
	t := NewTableCap(1024, 0)
	values := make([]Value, 1024)
	for i := range values {
		values[i] = Int(int64(i * 521 % len(values)))
		t.Set(Int(int64(i+1)), values[i])
	}
	args := []Value{TableVal(t)}
	b.ReportAllocs()
	for b.Loop() {
		copy(t.arr, values)
		Call(e, fn, args)
	}
}

func BenchmarkLibraryUTF8Len(b *testing.B) {
	for _, tc := range []struct{ name, text string }{
		{"ascii", strings.Repeat("a", 4096)},
		{"mixed", strings.Repeat("hello世界😀", 256)},
		{"wide", strings.Repeat("世界😀", 409)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			args := []Value{String(tc.text)}
			b.SetBytes(int64(len(tc.text)))
			b.ReportAllocs()
			for b.Loop() {
				_ = utf8Len(nil, args)
			}
		})
	}
}

func BenchmarkLibraryUTF8Char(b *testing.B) {
	for _, tc := range []struct {
		name string
		cp   int64
	}{{"ascii", 'a'}, {"wide", 0x7fffffff}} {
		b.Run(tc.name, func(b *testing.B) {
			args := make([]Value, 1024)
			for i := range args {
				args[i] = Int(tc.cp)
			}
			b.ReportAllocs()
			for b.Loop() {
				_ = utf8Char(nil, args)
			}
		})
	}
}

func BenchmarkLibraryTimeSleepZero(b *testing.B) {
	e := NewWithLibraries(TimeLibrary)
	fn := e.Get("time").Table().Get(String("sleep"))
	b.ReportAllocs()
	for b.Loop() {
		Call(e, fn, nil)
	}
}

func BenchmarkLibraryPackRetainedFields(b *testing.B) {
	const count = 32
	src := "\x10" + strings.Repeat("a", 16) + strings.Repeat("0", 1<<20)
	fields := make([]Value, count)
	for i := 0; b.Loop(); i++ {
		packet := strings.Clone(src)
		fields[i%count] = strUnpack(nil, []Value{String("s1"), String(packet)})[0]
	}
	// Profile live heap while keeping the extracted fields, not the packets.
	b.Cleanup(func() {
		retainedPackFields = fields
		runtime.GC()
	})
}

var retainedPackFields []Value

func BenchmarkLibraryTablePackSparse(b *testing.B) {
	e := NewWithLibraries(TableLibrary)
	fn := e.Get("table").Table().Get(String("pack"))
	args := make([]Value, 1024)
	for i := 1; i < len(args); i++ {
		args[i] = Int(int64(i))
	}
	b.ReportAllocs()
	for b.Loop() {
		Call1(e, fn, args)
	}
}

func BenchmarkLibraryTraceback(b *testing.B) {
	e := NewWithLibraries(DebugLibrary)
	for i := range 128 {
		e.SetCallLine(i + 1)
		e.PushFrameToken("@source.lua", "function_name")
	}
	for _, tc := range []struct {
		name  string
		level int64
	}{{"full", 1}, {"skip", 124}} {
		b.Run(tc.name, func(b *testing.B) {
			args := []Value{Nil, Int(tc.level)}
			b.ReportAllocs()
			for b.Loop() {
				_ = debugTraceback(e, args)
			}
		})
	}
}
