package runtime

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// serveOpts builds an http.serve options table from alternating key, value
// pairs.
func serveOpts(pairs ...any) Value {
	t := NewTable()
	for i := 0; i+1 < len(pairs); i += 2 {
		t.Set(String(pairs[i].(string)), Pack(pairs[i+1]))
	}
	return TableVal(t)
}

// srvMethod calls a server method the way Lua's colon syntax does: the
// server table as the first argument.
func srvMethod(t *testing.T, e *Env, srv Value, name string, args ...Value) []Value {
	t.Helper()
	fn := srv.Table().Get(String(name))
	if fn.Closure() == nil {
		t.Fatalf("server.%s is missing or not a function (got %s)", name, ToString(fn))
	}
	return Call(e, fn, append([]Value{srv}, args...))
}

// srvNextNoRequest fails the test when a request arrives: the negative
// paths (timeout, close, cancel) run while no client is talking.
func srvNextNoRequest(t *testing.T, e *Env, srv Value, timeout Value) []Value {
	t.Helper()
	rets := srvMethod(t, e, srv, "next", timeout)
	if !rets[0].IsNil() {
		t.Fatalf("server.next returned %s, want nil while no client is talking", rets[0].Type())
	}
	return rets
}

func TestHTTPServeCallback(t *testing.T) {
	e := libStdEnv(t)
	srv := libStdCall(t, e, "http", "serve", serveOpts("host", "127.0.0.1", "port", 0))
	s := srv.Table()
	if s == nil {
		t.Fatalf("http.serve returned %s, want a table", srv.Type())
	}
	host := ToString(s.Get(String("host")))
	port, _ := ToNumber(s.Get(String("port")))
	addr := ToString(s.Get(String("address")))
	if host != "127.0.0.1" || addr == "" || !strings.HasSuffix(addr, fmt.Sprintf(":%d", int(port))) {
		t.Fatalf("server fields host=%s port=%v address=%s do not agree", host, port, addr)
	}
	if port == 0 {
		t.Fatalf("the OS-assigned port did not land in server.port")
	}

	status := make(chan int, 1)
	body := make(chan string, 1)
	go func() {
		res, err := http.Get(fmt.Sprintf("http://%s/auth/callback?code=abc123&state=st%%20ate", addr))
		if err != nil {
			status <- -1
			body <- err.Error()
			return
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		status <- res.StatusCode
		body <- string(b)
	}()

	rets := srvMethod(t, e, srv, "next", Number(10))
	req := rets[0].Table()
	if req == nil {
		t.Fatalf("server.next returned %s, want a request table", rets[0].Type())
	}
	if m := ToString(req.Get(String("method"))); m != "GET" {
		t.Fatalf("req.method = %q, want GET", m)
	}
	if p := ToString(req.Get(String("path"))); p != "/auth/callback" {
		t.Fatalf("req.path = %q, want /auth/callback", p)
	}
	q := req.Get(String("query")).Table()
	if q == nil {
		t.Fatalf("req.query is %s, want a table", req.Get(String("query")).Type())
	}
	if code := ToString(q.Get(String("code"))); code != "abc123" {
		t.Fatalf("req.query.code = %q, want abc123", code)
	}
	if st := ToString(q.Get(String("state"))); st != "st ate" {
		t.Fatalf("req.query.state = %q, want the decoded %q", st, "st ate")
	}
	if req.Get(String("remote_addr")).IsNil() {
		t.Fatalf("req.remote_addr is missing")
	}
	hdrs := req.Get(String("headers"))
	if Index(e, hdrs, String("User-Agent")).IsNil() {
		t.Fatalf("req.headers misses User-Agent (case-insensitive lookup broken)")
	}
	if u := ToString(req.Get(String("url"))); !strings.HasPrefix(u, "http://"+addr+"/auth/callback") {
		t.Fatalf("req.url = %q, want a URL on %s", u, addr)
	}

	rep := srvMethod(t, e, srv, "reply", rets[0], String("<h1>Signed in</h1>"))
	if !rep[0].Truth() {
		t.Fatalf("server.reply = %s, want true", ToString(rep[0]))
	}
	if got := <-status; got != 200 {
		t.Fatalf("client status = %d (%s), want 200", got, <-body)
	}
	if got := <-body; got != "<h1>Signed in</h1>" {
		t.Fatalf("client body = %q", got)
	}

	rets = srvMethod(t, e, srv, "close")
	if !rets[0].Truth() {
		t.Fatalf("server.close = %s, want true", ToString(rets[0]))
	}
}

func TestHTTPServeReplyTable(t *testing.T) {
	e := libStdEnv(t)
	srv := libStdCall(t, e, "http", "serve", serveOpts("port", 0))
	addr := ToString(srv.Table().Get(String("address")))

	status := make(chan int, 1)
	head := make(chan http.Header, 1)
	body := make(chan string, 1)
	go func() {
		res, err := http.Post("http://"+addr+"/hook",
			"application/json", bytes.NewBufferString(`{"event":"push"}`))
		if err != nil {
			status <- -1
			head <- nil
			body <- err.Error()
			return
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		status <- res.StatusCode
		head <- res.Header
		body <- string(b)
	}()

	rets := srvMethod(t, e, srv, "next", Number(10))
	req := rets[0].Table()
	if m := ToString(req.Get(String("method"))); m != "POST" {
		t.Fatalf("req.method = %q, want POST", m)
	}
	if b := ToString(req.Get(String("body"))); b != `{"event":"push"}` {
		t.Fatalf("req.body = %q", b)
	}
	if Index(e, req.Get(String("headers")), String("content-type")).IsNil() {
		t.Fatalf("req.headers misses content-type")
	}

	reply := NewTable()
	reply.Set(String("status"), Int(201))
	hdrs := NewTable()
	hdrs.Set(String("X-Tag"), String("webhook"))
	reply.Set(String("headers"), TableVal(hdrs))
	reply.Set(String("body"), String(`{"ok":true}`))
	rep := srvMethod(t, e, srv, "reply", rets[0], TableVal(reply))
	if !rep[0].Truth() {
		t.Fatalf("server.reply = %s, want true", ToString(rep[0]))
	}
	if got := <-status; got != 201 {
		t.Fatalf("client status = %d (%s), want 201", got, <-body)
	}
	if xtag := (<-head).Get("X-Tag"); xtag != "webhook" {
		t.Fatalf("client X-Tag = %q, want webhook", xtag)
	}
	if got := <-body; got != `{"ok":true}` {
		t.Fatalf("client body = %q", got)
	}
	srvMethod(t, e, srv, "close")
}

func TestHTTPServeNextTimeout(t *testing.T) {
	e := libStdEnv(t)
	srv := libStdCall(t, e, "http", "serve", serveOpts("port", 0))
	start := time.Now()
	rets := srvNextNoRequest(t, e, srv, Number(0.05))
	if reason := ToString(rets[1]); reason != "timeout" {
		t.Fatalf("server.next(0.05) reason = %v, want \"timeout\"", rets[1])
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("server.next(0.05) returned after %v", elapsed)
	}
	srvMethod(t, e, srv, "close")
}

func TestHTTPServeClosed(t *testing.T) {
	e := libStdEnv(t)
	srv := libStdCall(t, e, "http", "serve", serveOpts("port", 0))
	rets := srvMethod(t, e, srv, "close")
	if !rets[0].Truth() {
		t.Fatalf("server.close = %s, want true", ToString(rets[0]))
	}
	// Closing twice is fine, and a next after close reports why it stopped.
	rets = srvMethod(t, e, srv, "close")
	if !rets[0].Truth() {
		t.Fatalf("second server.close = %s, want true", ToString(rets[0]))
	}
	rets = srvNextNoRequest(t, e, srv, Nil)
	if reason := ToString(rets[1]); reason != "closed" {
		t.Fatalf("next after close reason = %v, want \"closed\"", rets[1])
	}
	// A request table that did not come from next is a type error, like
	// any other bad argument.
	err := Protect(func() { srvMethod(t, e, srv, "reply", TableVal(NewTable()), String("late")) })
	if err == nil || !strings.Contains(err.Error(), "a request from http.server.next expected") {
		t.Fatalf("reply on a foreign request table = %v, want a bad argument error", err)
	}
}

func TestHTTPServeReplyAfterClose(t *testing.T) {
	e := libStdEnv(t)
	srv := libStdCall(t, e, "http", "serve", serveOpts("port", 0))

	done := make(chan struct{})
	go func() {
		defer close(done)
		res, err := http.Get("http://" + ToString(srv.Table().Get(String("address"))) + "/late")
		if err == nil {
			_, _ = io.ReadAll(res.Body)
			_ = res.Body.Close()
		}
	}()

	rets := srvMethod(t, e, srv, "next", Number(10))
	req := rets[0]
	// Closing the server kills the connection, so the accept loop gives up
	// on this request; the reply then reports the client instead of lying.
	srvMethod(t, e, srv, "close")
	rets = srvMethod(t, e, srv, "reply", req, String("too late"))
	if !rets[0].IsNil() {
		t.Fatalf("reply after close = %s, want nil", ToString(rets[0]))
	}
	if reason := ToString(rets[1]); reason != "client closed the connection" {
		t.Fatalf("reply after close reason = %q, want \"client closed the connection\"", reason)
	}
	<-done
}

func TestHTTPServeCanceled(t *testing.T) {
	e := libStdEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	prev := e.SetContext(ctx)
	defer e.SetContext(prev)

	srv := libStdCall(t, e, "http", "serve", serveOpts("port", 0))
	cancel()
	rets := srvNextNoRequest(t, e, srv, Nil)
	if reason := ToString(rets[1]); reason != "canceled" {
		t.Fatalf("next after cancel reason = %v, want \"canceled\"", rets[1])
	}
	// The cancel also stopped the server, and the reason stays "canceled":
	// the dead context is what a script keeps hearing after a host tore
	// everything down.
	rets = srvNextNoRequest(t, e, srv, Nil)
	if reason := ToString(rets[1]); reason != "canceled" {
		t.Fatalf("next after cancel+close reason = %v, want \"canceled\"", rets[1])
	}
}

func TestHTTPServePortBusy(t *testing.T) {
	e := libStdEnv(t)
	srv := libStdCall(t, e, "http", "serve", serveOpts("port", 0))
	port, _ := ToNumber(srv.Table().Get(String("port")))
	err := Protect(func() {
		libStdCallN(t, e, "http", "serve", serveOpts("port", int(port)))
	})
	if err == nil || !strings.Contains(err.Error(), "http.serve:") {
		t.Fatalf("serving a bound port twice = %v, want an http.serve error", err)
	}
	srvMethod(t, e, srv, "close")
}

func TestHTTPServeReplyErrors(t *testing.T) {
	e := libStdEnv(t)
	srv := libStdCall(t, e, "http", "serve", serveOpts("port", 0))
	addr := ToString(srv.Table().Get(String("address")))

	done := make(chan struct{})
	go func() {
		defer close(done)
		res, err := http.Get("http://" + addr + "/x")
		if err == nil {
			_, _ = io.ReadAll(res.Body)
			_ = res.Body.Close()
		}
	}()

	rets := srvMethod(t, e, srv, "next", Number(10))
	req := rets[0]

	// A number is not a response shape.
	rets = srvMethod(t, e, srv, "reply", req, Int(1))
	if reason := ToString(rets[1]); !strings.Contains(reason, "response must be a body string") {
		t.Fatalf("reply(number) reason = %v", rets[1])
	}
	// A bad status raises, leaving the request unanswered.
	err := Protect(func() { srvMethod(t, e, srv, "reply", req, serveOpts("status", 99999)) })
	if err == nil || !strings.Contains(err.Error(), "response.status must be an HTTP status code") {
		t.Fatalf("reply with status 99999 = %v, want an error", err)
	}
	// Two replies: the second finds the request answered.
	rep := srvMethod(t, e, srv, "reply", req, String("first"))
	if !rep[0].Truth() {
		t.Fatalf("first reply = %s", ToString(rep[0]))
	}
	rets = srvMethod(t, e, srv, "reply", req, String("second"))
	if reason := ToString(rets[1]); reason != "request already answered" {
		t.Fatalf("second reply reason = %v, want \"request already answered\"", rets[1])
	}
	<-done
	srvMethod(t, e, srv, "close")
}

func TestHTTPServeOversizedBody(t *testing.T) {
	e := libStdEnv(t)
	srv := libStdCall(t, e, "http", "serve", serveOpts("port", 0))
	addr := ToString(srv.Table().Get(String("address")))

	status := make(chan int, 1)
	go func() {
		res, err := http.Post("http://"+addr+"/big", "text/plain",
			bytes.NewReader(make([]byte, httpServeMaxBody+1)))
		if err != nil {
			status <- -1
			return
		}
		_, _ = io.ReadAll(res.Body)
		_ = res.Body.Close()
		status <- res.StatusCode
	}()

	// The oversized request is answered 413 and never reaches Lua.
	rets := srvNextNoRequest(t, e, srv, Number(2))
	if reason := ToString(rets[1]); reason != "timeout" {
		t.Fatalf("next with only an oversized client reason = %v, want \"timeout\"", rets[1])
	}
	if got := <-status; got != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", got)
	}
	srvMethod(t, e, srv, "close")
}

func TestHTTPServeBadOptions(t *testing.T) {
	e := libStdEnv(t)
	cases := []struct {
		name string
		opts Value
		want string
	}{
		{"not a table", String("x"), "options table expected"},
		{"empty host", serveOpts("host", ""), "options.host must be a non-empty string"},
		{"bad port type", serveOpts("port", "x"), "options.port must be a TCP port number"},
		{"port too big", serveOpts("port", 70000), "options.port must be a TCP port number"},
		{"port fractional", serveOpts("port", 1.5), "options.port must be a TCP port number"},
	}
	for _, tc := range cases {
		err := Protect(func() { libStdCallN(t, e, "http", "serve", tc.opts) })
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("http.serve %s = %v, want %q", tc.name, err, tc.want)
		}
	}
}
