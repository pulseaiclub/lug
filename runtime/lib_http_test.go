package runtime

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// httpOpts builds an http options table from alternating key, value pairs.
func httpOpts(pairs ...any) Value {
	tbl := NewTable()
	for i := 0; i+1 < len(pairs); i += 2 {
		tbl.Set(String(pairs[i].(string)), Pack(pairs[i+1]))
	}
	return TableVal(tbl)
}

// httpMethod calls a response method the way Lua's colon syntax does: the
// response value as the first argument.
func httpMethod(t *testing.T, e *Env, res Value, name string, args ...Value) Value {
	t.Helper()
	fn := res.Table().Get(String(name))
	if fn.Closure() == nil {
		t.Fatalf("response.%s is missing or not a function (got %s)", name, ToString(fn))
	}
	return Pick(Call(e, fn, append([]Value{res}, args...)), 0)
}

func httpCall(t *testing.T, e *Env, name string, args ...Value) []Value {
	t.Helper()
	return libStdCallN(t, e, "http", name, args...)
}

type httpSeen struct {
	method      string
	path        string
	contentType string
	auth        string
	body        string
}

func TestHTTPRequest(t *testing.T) {
	e := libStdEnv(t)
	seen := make(chan httpSeen, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen <- httpSeen{
			method:      r.Method,
			path:        r.URL.Path,
			contentType: r.Header.Get("Content-Type"),
			auth:        r.Header.Get("Authorization"),
			body:        string(body),
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Test", "yes")
		_, _ = fmt.Fprint(w, `{"ok":true}`)
	}))
	defer server.Close()

	headers := NewTable()
	headers.Set(String("Authorization"), String("Bearer tok"))
	payload := NewTable()
	payload.Set(String("model"), String("m"))
	payload.Set(String("stream"), True)

	got := <-func() chan httpSeen {
		res := libStdCall(t, e, "http", "request", httpOpts(
			"url", server.URL+"/v1/chat",
			"headers", TableVal(headers),
			"json", TableVal(payload),
		))
		tbl := res.Table()
		if tbl == nil {
			t.Fatalf("http.request returned %s, want a table", res.Type())
		}
		libStdNum(t, tbl.Get(String("status")), 200)
		libStdStr(t, tbl.Get(String("status_text")), "OK")
		libStdStr(t, tbl.Get(String("body")), `{"ok":true}`)

		respHeaders := tbl.Get(String("headers"))
		libStdStr(t, respHeaders.Table().Get(String("content-type")), "application/json")
		// Lookups ignore case through the headers table's __index.
		libStdStr(t, Index(e, respHeaders, String("Content-Type")), "application/json")
		libStdStr(t, Index(e, respHeaders, String("X-Test")), "yes")
		return seen
	}()

	if got.method != "POST" {
		t.Fatalf("method = %q, want POST (inferred from the json body)", got.method)
	}
	if got.path != "/v1/chat" {
		t.Fatalf("path = %q, want /v1/chat", got.path)
	}
	if got.contentType != "application/json" {
		t.Fatalf("content-type = %q, want application/json", got.contentType)
	}
	if got.auth != "Bearer tok" {
		t.Fatalf("authorization = %q, want Bearer tok", got.auth)
	}
	if got.body != `{"model":"m","stream":true}` {
		t.Fatalf("request body = %q", got.body)
	}
}

func TestHTTPRequestDefaults(t *testing.T) {
	e := libStdEnv(t)
	seen := make(chan httpSeen, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen <- httpSeen{method: r.Method, contentType: r.Header.Get("Content-Type"), body: string(body)}
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer server.Close()

	// No body: GET, no content type invented.
	libStdCall(t, e, "http", "request", httpOpts("url", server.URL))
	// A raw string body: POST, body passed as it is.
	libStdCall(t, e, "http", "request", httpOpts("url", server.URL, "body", "raw=1"))
	// An explicit method wins, and an explicit content type is kept.
	headers := NewTable()
	headers.Set(String("Content-Type"), String("application/x-www-form-urlencoded"))
	libStdCall(t, e, "http", "request", httpOpts(
		"url", server.URL, "method", "put", "headers", TableVal(headers), "json", TableVal(NewTable()),
	))

	first := <-seen
	if first.method != "GET" || first.contentType != "" {
		t.Fatalf("empty options sent %+v, want GET with no content type", first)
	}
	second := <-seen
	if second.method != "POST" || second.body != "raw=1" {
		t.Fatalf("string body sent %+v, want POST raw=1", second)
	}
	third := <-seen
	if third.method != "PUT" {
		t.Fatalf("explicit method = %q, want PUT", third.method)
	}
	if third.contentType != "application/x-www-form-urlencoded" {
		t.Fatalf("explicit content type = %q, want it kept", third.contentType)
	}
}

func TestHTTPRequestRedirectReplaysBody(t *testing.T) {
	e := libStdEnv(t)
	const payload = "binary\x00body\xff"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || r.ContentLength != int64(len(payload)) {
			http.Error(w, "invalid redirected request", http.StatusBadRequest)
			return
		}
		_, _ = w.Write(body)
	}))
	defer server.Close()

	res := libStdCall(t, e, "http", "request", httpOpts("url", server.URL, "body", payload))
	libStdNum(t, res.Table().Get(String("status")), 200)
	libStdStr(t, res.Table().Get(String("body")), payload)
}

func TestHTTPRequestNon2xxIsAResponse(t *testing.T) {
	e := libStdEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, "no such model")
	}))
	defer server.Close()

	res := libStdCall(t, e, "http", "request", httpOpts("url", server.URL))
	libStdNum(t, res.Table().Get(String("status")), 404)
	libStdStr(t, res.Table().Get(String("status_text")), "Not Found")
	libStdStr(t, res.Table().Get(String("body")), "no such model")
}

func TestHTTPRequestTimeout(t *testing.T) {
	e := libStdEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // hold the response until the client gives up
	}))
	defer server.Close()

	libStdErr(t, "http.request: timed out after 0.05s", func() {
		libStdCall(t, e, "http", "request", httpOpts("url", server.URL, "timeout", 0.05))
	})
}

func TestHTTPOptionsErrors(t *testing.T) {
	e := libStdEnv(t)
	badHeaders := NewTable()
	badHeaders.Set(String("X"), Number(1))
	badKey := NewTable()
	badKey.Set(Number(1), String("x"))

	libStdErr(t, "http.request: options.url is required", func() {
		libStdCall(t, e, "http", "request", httpOpts())
	})
	libStdErr(t, "options.url is required", func() {
		libStdCall(t, e, "http", "request", TableVal(NewTable()))
	})
	libStdErr(t, "options table expected", func() {
		libStdCall(t, e, "http", "request", String("http://x"))
	})
	libStdErr(t, "give options.body or options.json, not both", func() {
		libStdCall(t, e, "http", "request", httpOpts("url", "http://x", "body", "a", "json", TableVal(NewTable())))
	})
	libStdErr(t, "options.body must be a string", func() {
		libStdCall(t, e, "http", "request", httpOpts("url", "http://x", "body", Number(1)))
	})
	libStdErr(t, "options.method must be a non-empty string", func() {
		libStdCall(t, e, "http", "request", httpOpts("url", "http://x", "method", ""))
	})
	for _, timeout := range []float64{0, math.NaN(), math.Inf(1), 1e10} {
		libStdErr(t, "options.timeout must be a positive number of seconds", func() {
			libStdCall(t, e, "http", "request", httpOpts("url", "http://x", "timeout", timeout))
		})
	}
	libStdErr(t, "options.headers must be a table of strings", func() {
		libStdCall(t, e, "http", "request", httpOpts("url", "http://x", "headers", "X: 1"))
	})
	libStdErr(t, `options.headers["X"] must be a string`, func() {
		libStdCall(t, e, "http", "request", httpOpts("url", "http://x", "headers", TableVal(badHeaders)))
	})
	libStdErr(t, "options.headers keys must be strings", func() {
		libStdCall(t, e, "http", "request", httpOpts("url", "http://x", "headers", TableVal(badKey)))
	})
}

func TestHTTPOpenRead(t *testing.T) {
	e := libStdEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprint(w, "hello world")
	}))
	defer server.Close()

	res := httpCall(t, e, "open", httpOpts("url", server.URL))[0]
	libStdNum(t, res.Table().Get(String("status")), 200)
	libStdStr(t, httpMethod(t, e, res, "read", Number(5)), "hello")
	libStdStr(t, httpMethod(t, e, res, "read"), " world")
	libStdStr(t, httpMethod(t, e, res, "read"), "")
	libStdStr(t, httpMethod(t, e, res, "read", Number(4)), "")
	// Close after the end of the body is a no-op.
	httpMethod(t, e, res, "close")

	// Closing early makes further reads an error, not a silent "".
	res = httpCall(t, e, "open", httpOpts("url", server.URL))[0]
	libStdStr(t, httpMethod(t, e, res, "read", Number(1)), "h")
	httpMethod(t, e, res, "close")
	libStdErr(t, "http: the response body is closed", func() {
		httpMethod(t, e, res, "read")
	})
	libStdErr(t, "http: the response body is closed", func() {
		httpMethod(t, e, res, "lines")
	})

	// read(n) validates its size and bounds the allocation.
	res = httpCall(t, e, "open", httpOpts("url", server.URL))[0]
	defer httpMethod(t, e, res, "close")
	libStdErr(t, "read size must be a positive integer", func() {
		httpMethod(t, e, res, "read", Number(0))
	})
	libStdErr(t, "read size must be a positive integer", func() {
		httpMethod(t, e, res, "read", String("many"))
	})
	libStdErr(t, "read size 100000000", func() {
		httpMethod(t, e, res, "read", Number(100000000))
	})
}

func TestHTTPOpenHeadTimeout(t *testing.T) {
	e := libStdEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()

	libStdErr(t, "http.open: timed out after 0.05s waiting for the response", func() {
		httpCall(t, e, "open", httpOpts("url", server.URL, "timeout", 0.05))
	})
}

func TestHTTPOpenLines(t *testing.T) {
	e := libStdEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "a\nb\r\n\nc")
	}))
	defer server.Close()

	res := httpCall(t, e, "open", httpOpts("url", server.URL))[0]
	iter := httpMethod(t, e, res, "lines")
	want := []string{"a", "b", "", "c"}
	for _, w := range want {
		libStdStr(t, Call1(e, iter, nil), w)
	}
	if got := Call1(e, iter, nil); !got.IsNil() {
		t.Fatalf("lines iterator past the end = %s, want nil", ToString(got))
	}
	if got := Call1(e, iter, nil); !got.IsNil() {
		t.Fatalf("lines iterator stayed exhausted = %s, want nil", ToString(got))
	}
}

func TestHTTPOpenSSE(t *testing.T) {
	e := libStdEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// A comment, a named event, multi-line data, CRLF blank lines, a
		// persistent id, and a final event without a blank line.
		_, _ = fmt.Fprint(w, ": keepalive\n\n")
		_, _ = fmt.Fprint(w, "event: delta\ndata: {\"a\":1}\n\n")
		_, _ = fmt.Fprint(w, "data: line1\ndata: line2\nid: 7\n\n")
		_, _ = fmt.Fprint(w, "data: {\"tail\":true}\r\n\r\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n")
	}))
	defer server.Close()

	res := httpCall(t, e, "open", httpOpts("url", server.URL))[0]
	iter := httpMethod(t, e, res, "sse")
	type event struct{ name, data, id string }
	var got []event
	for {
		v := Call1(e, iter, nil)
		if v.IsNil() {
			break
		}
		tbl := v.Table()
		if tbl == nil {
			t.Fatalf("sse event = %s, want a table", v.Type())
		}
		ev := event{name: tbl.Get(String("event")).Str(), data: tbl.Get(String("data")).Str()}
		if id := tbl.Get(String("id")); !id.IsNil() {
			ev.id = id.Str()
		}
		got = append(got, ev)
	}
	want := []event{
		{name: "delta", data: `{"a":1}`},
		{name: "message", data: "line1\nline2", id: "7"},
		{name: "message", data: `{"tail":true}`, id: "7"},
		{name: "message", data: "[DONE]", id: "7"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d events %+v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event %d = %+v, want %+v", i+1, got[i], want[i])
		}
	}
	if v := Call1(e, iter, nil); !v.IsNil() {
		t.Fatalf("sse iterator past the end = %s, want nil", ToString(v))
	}
}

// collectEvents returns a Lua callback that records every event's data and
// answers the given value (True continues, False stops the stream).
func collectEvents(answer Value) (Value, *[]string) {
	seen := &[]string{}
	cb := NewClosure(func(_ *Env, args []Value) []Value {
		*seen = append(*seen, Arg(args, 0).Table().Get(String("data")).Str())
		return []Value{answer}
	}, "on_event")
	return cb, seen
}

func TestHTTPSSECallback(t *testing.T) {
	e := libStdEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = fmt.Fprint(w, "data: one\n\ndata: two\n\ndata: three\n\n")
	}))
	defer server.Close()

	cb, seen := collectEvents(True)
	rets := httpCall(t, e, "sse", httpOpts("url", server.URL, "method", "GET"), cb)
	if strings.Join(*seen, ",") != "one,two,three" {
		t.Fatalf("callback saw %v, want one,two,three", *seen)
	}
	// The callback may also be given as options.on_event.
	cb, seen = collectEvents(True)
	httpCall(t, e, "sse", httpOpts("url", server.URL, "method", "GET", "on_event", cb))
	if strings.Join(*seen, ",") != "one,two,three" {
		t.Fatalf("options.on_event saw %v, want one,two,three", *seen)
	}
	// What http.sse returns is the response's status and headers.
	libStdNum(t, rets[0].Table().Get(String("status")), 200)
	libStdStr(t, rets[0].Table().Get(String("headers")).Table().Get(String("content-type")), "text/event-stream; charset=utf-8")

	// Returning false ends the stream after that event.
	blocked := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done() // never send a second event
		close(blocked)
	}))
	defer slow.Close()
	stop, seen := collectEvents(False)
	done := make(chan struct{})
	go func() {
		defer close(done)
		httpCall(t, e, "sse", httpOpts("url", slow.URL, "method", "GET"), stop)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("http.sse did not stop after on_event returned false")
	}
	if strings.Join(*seen, ",") != "first" {
		t.Fatalf("stopped callback saw %v, want first", *seen)
	}
}

func TestHTTPSSEErrors(t *testing.T) {
	e := libStdEnv(t)
	cb, _ := collectEvents(True)

	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"error":{"message":"bad key"}}`)
	}))
	defer unauthorized.Close()
	libStdErr(t, `http.sse: HTTP 401 Unauthorized: {"error":{"message":"bad key"}}`, func() {
		libStdCall(t, e, "http", "sse", httpOpts("url", unauthorized.URL), cb)
	})

	notSSE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"models":[]}`)
	}))
	defer notSSE.Close()
	libStdErr(t, `http.sse: content-type is "application/json", want text/event-stream: {"models":[]}`, func() {
		libStdCall(t, e, "http", "sse", httpOpts("url", notSSE.URL), cb)
	})

	libStdErr(t, "http.sse: on_event must be a function", func() {
		libStdCall(t, e, "http", "sse", httpOpts("url", "http://127.0.0.1:1"))
	})
	libStdErr(t, `http.sse: Post "http://127.0.0.1:1"`, func() {
		libStdCall(t, e, "http", "sse", httpOpts("url", "http://127.0.0.1:1", "json", TableVal(NewTable())), cb)
	})
}

func TestHTTPContextCancellation(t *testing.T) {
	e := libStdEnv(t)
	requestDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(requestDone)
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	prev := e.SetContext(ctx)
	defer e.SetContext(prev)
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	cb, seen := collectEvents(True)
	libStdErr(t, "context canceled", func() {
		libStdCall(t, e, "http", "sse", httpOpts("url", server.URL, "method", "GET"), cb)
	})
	if strings.Join(*seen, ",") != "first" {
		t.Fatalf("callback saw %v, want the event before cancellation", *seen)
	}
	select {
	case <-requestDone:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelling the Env context did not abort the request")
	}

	// A cancelled context aborts a request that has not started its body yet.
	cancelled, stop := context.WithCancel(context.Background())
	stop()
	e.SetContext(cancelled)
	libStdErr(t, "context canceled", func() {
		libStdCall(t, e, "http", "request", httpOpts("url", server.URL))
	})
}

func TestHTTPOpenStatusIsNotRaised(t *testing.T) {
	e := libStdEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprint(w, "slow down")
	}))
	defer server.Close()

	res := httpCall(t, e, "open", httpOpts("url", server.URL))[0]
	libStdNum(t, res.Table().Get(String("status")), 429)
	libStdStr(t, httpMethod(t, e, res, "read"), "slow down")
}

func TestHTTPEnvContextDefaultsToBackground(t *testing.T) {
	e := libStdEnv(t)
	if e.Context() == nil {
		t.Fatal("Env.Context() = nil, want context.Background()")
	}
	if err := e.Context().Err(); err != nil {
		t.Fatalf("default Env context is already done: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prev := e.SetContext(ctx)
	if e.Context() != ctx {
		t.Fatal("Env.Context() did not return the context SetContext set")
	}
	e.SetContext(prev)
	if err := e.Context().Err(); err != nil {
		t.Fatalf("restored Env context is done: %v", err)
	}
}
