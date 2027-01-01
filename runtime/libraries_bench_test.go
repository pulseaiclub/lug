package runtime

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func BenchmarkLibraryHTTPRequestBuild(b *testing.B) {
	args := []Value{httpOpts("url", "http://example.test", "body", strings.Repeat("a", 64<<10))}
	b.ReportAllocs()
	for b.Loop() {
		o := parseHTTPOptions("http.request", args)
		req, err := newHTTPRequest(context.Background(), o)
		if err != nil || req.ContentLength != 64<<10 {
			b.Fatalf("unexpected request: %v, %v", req, err)
		}
	}
}

func BenchmarkLibraryHTTPStream(b *testing.B) {
	const line = "data: {\"token\":\"word\"}\n\n"
	payload := strings.Repeat(line, 64)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	for b.Loop() {
		body := &httpBody{body: io.NopCloser(strings.NewReader(payload)), cancel: func() {}}
		stream := sseReader{reader: body.bufio(), body: body}
		for !stream.next().IsNil() {
		}
	}
}

func BenchmarkLibraryHTTPHeaders(b *testing.B) {
	h := http.Header{
		"Cache-Control": {"no-cache"}, "Content-Type": {"text/plain"},
		"Date": {"Fri, 01 Jan 2027 00:00:00 GMT"}, "Vary": {"Accept", "Accept-Encoding"},
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = responseHeaders(h)
	}
}

func BenchmarkLibraryJSONEncodeNumbers(b *testing.B) {
	t := NewTableCap(256, 0)
	for i := range 256 {
		t.Set(Int(int64(i+1)), Number(float64(i)/7))
	}
	v := TableVal(t)
	b.ReportAllocs()
	for b.Loop() {
		_ = encodeJSON(v)
	}
}

func BenchmarkLibraryURLQuery(b *testing.B) {
	for _, n := range []int{1, 64} {
		b.Run(NumToStr(float64(n)), func(b *testing.B) {
			items := NewTableCap(n, 0)
			for i := range n {
				items.Set(Int(int64(i+1)), String("blue green"))
			}
			t := NewTable()
			t.Set(String("filter by"), TableVal(items))
			b.ReportAllocs()
			for b.Loop() {
				_ = urlQuery(t)
			}
		})
	}
}

func BenchmarkLibraryIOReadNumber(b *testing.B) {
	for _, input := range []struct{ name, s string }{
		{"decimal", "12.345 "}, {"long", strings.Repeat("0", 256) + "123 "}, {"suffix", "12tail "},
	} {
		b.Run(input.name, func(b *testing.B) {
			r := strings.NewReader(input.s)
			lf := luaFile{reader: bufio.NewReader(r)}
			b.ReportAllocs()
			for b.Loop() {
				r.Reset(input.s)
				lf.reader.Reset(r)
				_, _ = lf.ioReadNumber()
			}
		})
	}
}

func BenchmarkLibraryStringGsub(b *testing.B) {
	for _, input := range []struct{ name, repl string }{{"literal", "word"}, {"capture", "[%1]"}} {
		b.Run(input.name, func(b *testing.B) {
			args := []Value{String(strings.Repeat("a1 ", 128)), String("(%w+)"), String(input.repl)}
			b.ReportAllocs()
			for b.Loop() {
				_ = strGsub(nil, args)
			}
		})
	}
}
