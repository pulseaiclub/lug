package runtime

import (
	"context"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"
)

// http.serve adds a local server to the http library: a script binds a
// port before it opens a browser (an OAuth callback lands on
// http://localhost:<port>/...) or while it waits for a webhook delivery:
//
//	local srv = http.serve{ host = "127.0.0.1", port = 1455 }
//	local req, err = srv:next(300)          -- one buffered request, or nil, reason
//	srv:reply(req, "<h1>Signed in</h1>")    -- body string, or {status, headers, body}
//	srv:close()
//
// One Env runs Lua on one goroutine, so the server never calls into Lua
// from its own goroutines: accepted requests are buffered, and the script's
// srv:next call hands one over on the calling goroutine. Blocking calls
// follow the Env's context, so cancelling it stops the server and wakes a
// waiting srv:next.
const (
	// httpServeMaxBody caps one request body read from the wire. Callbacks
	// and webhook deliveries are far smaller; a runaway client cannot pin
	// memory, and an oversized request is answered 413 without reaching Lua.
	httpServeMaxBody = 10 << 20
	// httpServeQueue is how many requests may wait for the script between
	// srv:next calls; further connections block until a slot frees.
	httpServeQueue = 64
	// httpServeDefaultContentType is the content type of a reply that does
	// not set one: localhost servers answer browsers.
	httpServeDefaultContentType = "text/html; charset=utf-8"
)

// serveRequest is one buffered request waiting between the accept loop and
// the script. The reply channel holds one response, so the deposit in
// srv:reply never blocks even if the client has gone away. The accept loop
// deposits the verdict on acked — response written (true), or client gone
// before any response (false) — so a reply that returned true reached the
// wire before a srv:close that follows can cut it off.
type serveRequest struct {
	r        *http.Request
	body     []byte
	reply    chan serveResponse
	acked    chan bool // the accept loop's verdict: written, or client gone
	answered bool      // set by srv:reply, which runs only on the Env's goroutine
}

// serveResponse is what srv:reply hands the accept loop.
type serveResponse struct {
	status int
	header http.Header
	body   []byte
}

// httpServer is the Go state behind an http.serve handle. The Env's
// goroutine owns every field except the mutex-guarded close path, which the
// context watcher also drives.
type httpServer struct {
	mu      sync.Mutex
	closed  bool
	doneCh  chan struct{} // closed once, when the server shuts down
	ln      net.Listener
	srv     *http.Server
	parent  context.Context // the Env's context, never cancelled by this server
	base    context.Context // derived from parent; close() releases it
	release context.CancelFunc
	queue   chan *serveRequest
}

// httpServeFn implements http.serve: bind host:port (defaults 127.0.0.1:0,
// so the OS picks the port and the result table carries the real one) and
// return the server handle {host, port, address, next, reply, close}.
func httpServeFn(env *Env, args []Value) []Value {
	v := Arg(args, 0)
	if v.Table() == nil {
		Errorf("bad argument #1 to 'serve' (options table expected, got %s)", v.Type())
	}
	opts := v.Table()

	host := "127.0.0.1"
	if h := opts.Get(String("host")); !h.IsNil() {
		if !h.IsString() || h.Str() == "" {
			Errorf("http.serve: options.host must be a non-empty string")
		}
		host = h.Str()
	}
	port := 0 // 0: the OS picks a port
	if p := opts.Get(String("port")); !p.IsNil() {
		f, ok := ToNumber(p)
		if !ok || f != math.Trunc(f) || f < 0 || f > 65535 {
			Errorf("http.serve: options.port must be a TCP port number")
		}
		port = int(f)
	}

	base, release := env.operationContext()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		release()
		Errorf("http.serve: %v", err)
	}
	s := &httpServer{
		doneCh:  make(chan struct{}),
		ln:      ln,
		parent:  env.Context(),
		base:    base,
		release: release,
		queue:   make(chan *serveRequest, httpServeQueue),
	}
	s.srv = &http.Server{
		Handler:           http.HandlerFunc(s.httpServeHandler),
		ReadHeaderTimeout: 10 * time.Second, // a stalled client must not hold a connection forever
	}
	go func() { _ = s.srv.Serve(ln) }() // returns once the listener closes
	// The Env context (host cancel or env close) stops the server; a close
	// that wins the race closes doneCh and the watcher exits.
	go func() {
		select {
		case <-base.Done():
			s.close()
		case <-s.doneCh:
		}
	}()

	t := NewTable()
	t.Set(String("host"), String(host))
	t.Set(String("port"), Int(int64(ln.Addr().(*net.TCPAddr).Port)))
	t.Set(String("address"), String(ln.Addr().String()))
	// srv:next(...) strips the receiver the way a colon call delivers it;
	// srv.next(...) works bare, like the http response methods.
	method := func(name string, fn Fn) {
		t.Set(String(name), NewClosure(func(env *Env, args []Value) []Value {
			if len(args) > 0 && args[0].Table() == t {
				args = args[1:]
			}
			return fn(env, args)
		}, "http.server."+name))
	}
	method("next", s.httpServerNext)
	method("reply", s.httpServerReply)
	method("close", s.httpServerClose)
	return []Value{TableVal(t)}
}

// close shuts the server down once: the listener stops accepting, active
// connections are released, and a waiting srv:next reports "closed".
func (s *httpServer) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.doneCh)
	s.mu.Unlock()
	_ = s.srv.Close() // also closes the listener and active connections
	s.release()
}

// httpServeHandler runs on the server's goroutines: buffer the request,
// queue it for Lua, then write the response the script handed back. A
// request the script never takes dies with its connection.
func (s *httpServer) httpServeHandler(w http.ResponseWriter, r *http.Request) {
	var body []byte
	if r.Body != nil {
		data, err := io.ReadAll(io.LimitReader(r.Body, httpServeMaxBody+1))
		if err != nil {
			return // the client went away mid-body; there is no request to hand over
		}
		if len(data) > httpServeMaxBody {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		body = data
	}
	req := &serveRequest{
		r:     r,
		body:  body,
		reply: make(chan serveResponse, 1),
		acked: make(chan bool, 1),
	}
	select {
	case s.queue <- req:
	case <-r.Context().Done(): // client gave up before the script got there
		return
	}
	select {
	case rep := <-req.reply:
		for k, vs := range rep.header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		if len(rep.body) > 0 && w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", httpServeDefaultContentType)
		}
		w.WriteHeader(rep.status)
		_, _ = w.Write(rep.body)
		req.acked <- true
	case <-r.Context().Done(): // closed or abandoned before the reply
		req.acked <- false
	}
}

// httpServerNext blocks until one request arrives, the server closes, the
// optional timeout (seconds) passes, or the Env's context is cancelled. It
// returns nil plus a short reason instead of a request in those cases.
func (s *httpServer) httpServerNext(_ *Env, args []Value) []Value {
	var timeC <-chan time.Time
	if v := Arg(args, 0); !v.IsNil() {
		f, ok := ToNumber(v)
		if !ok || f < 0 || math.IsNaN(f) {
			Errorf("http.server.next: timeout must be a non-negative number of seconds")
		}
		timer := time.NewTimer(time.Duration(f * float64(time.Second)))
		defer timer.Stop()
		timeC = timer.C
	}
	// A dead Env context outranks a closed server: the cancel is what a
	// script keeps hearing after the host tore everything down. The parent
	// (the Env's own context) is the tell: base is released by close too,
	// so its Err cannot distinguish a host cancel from srv:close.
	if s.parent.Err() != nil {
		s.close()
		return []Value{Nil, String("canceled")}
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return []Value{Nil, String("closed")}
	}
	// Prefer a queued request over a timer that is due: select would pick
	// between ready cases at random.
	select {
	case req := <-s.queue:
		return httpServerHand(req)
	default:
	}
	select {
	case req := <-s.queue:
		return httpServerHand(req)
	case <-timeC:
		return []Value{Nil, String("timeout")}
	case <-s.base.Done():
		s.close()
		return []Value{Nil, String("canceled")}
	}
}

// httpServerHand wraps a buffered request as the table the script sees. The
// userdata under _handle carries the reply channel back to srv:reply; it is
// internal (a copy of the request table without it cannot be replied to).
func httpServerHand(req *serveRequest) []Value {
	r := req.r
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	t := NewTable()
	t.Set(String("method"), String(r.Method))
	t.Set(String("url"), String(scheme+"://"+r.Host+r.URL.RequestURI()))
	t.Set(String("path"), String(r.URL.Path))
	t.Set(String("query"), TableVal(httpServeQuery(r.URL.RawQuery)))
	t.Set(String("headers"), TableVal(responseHeaders(r.Header)))
	t.Set(String("body"), String(string(req.body)))
	t.Set(String("remote_addr"), String(r.RemoteAddr))
	t.Set(String("_handle"), UserdataVal(NewUserdata(req)))
	return []Value{TableVal(t)}
}

// httpServeQuery decodes a request's query string, last value wins, keys
// sorted like url.parse_query. Malformed pairs are skipped rather than
// failing srv:next (a hostile probe must not turn into an unreplied
// request); the raw string stays readable on the url field.
func httpServeQuery(raw string) *Table {
	values, _ := url.ParseQuery(raw) // valid pairs come back even when one is malformed
	t := NewTable()
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		vs := values[k] // ParseQuery appends repeats; the last one wins
		t.Set(String(k), String(vs[len(vs)-1]))
	}
	return t
}

// httpServerReply writes the script's response for one request. The response
// is a body string (a 200 HTML page) or a table {status, headers, body}; the
// request must have come from this server's srv:next.
func (s *httpServer) httpServerReply(_ *Env, args []Value) []Value {
	req := httpServerReq("reply", Arg(args, 0))
	rep, ok := buildServeResponse("reply", Arg(args, 1))
	if !ok {
		return []Value{Nil, String("response must be a body string or a {status, headers, body} table")}
	}
	if req.answered {
		return []Value{Nil, String("request already answered")}
	}
	req.answered = true
	select {
	case req.reply <- rep:
	default: // the accept loop is gone; the wait below reports the client
	}
	// The response reaches the wire before this returns, so a srv:close
	// that follows cannot cut it off; a client that left first reports so.
	// An already-landed verdict wins over a connection that closed at the
	// same moment: select would pick between ready cases at random.
	ack := func(ok bool) []Value {
		if ok {
			return []Value{True}
		}
		return []Value{Nil, String("client closed the connection")}
	}
	select {
	case ok := <-req.acked:
		return ack(ok)
	default:
	}
	select {
	case ok := <-req.acked:
		return ack(ok)
	case <-req.r.Context().Done():
		return []Value{Nil, String("client closed the connection")}
	}
}

// httpServerReq unwraps the request table srv:next produced: its internal
// _handle userdata carries the reply channel back to the accept loop.
func httpServerReq(name string, v Value) *serveRequest {
	if t := v.Table(); t != nil {
		if u := t.Get(String("_handle")).Userdata(); u != nil {
			if req, ok := u.Data.(*serveRequest); ok {
				return req
			}
		}
	}
	Errorf("bad argument #1 to '%s' (a request from http.server.next expected, got %s)", name, v.Type())
	return nil
}

// buildServeResponse normalizes the response argument. The second result
// reports whether the response had a usable shape at all.
func buildServeResponse(name string, v Value) (serveResponse, bool) {
	switch {
	case v.IsString():
		return serveResponse{status: http.StatusOK, body: []byte(v.Str())}, true
	case v.Table() != nil:
		opts := v.Table()
		status := http.StatusOK
		if sv := opts.Get(String("status")); !sv.IsNil() {
			f, ok := ToNumber(sv)
			if !ok || f != math.Trunc(f) || f < 100 || f > 599 {
				Errorf("http.server.%s: response.status must be an HTTP status code", name)
			}
			status = int(f)
		}
		header := make(http.Header)
		if hv := opts.Get(String("headers")); !hv.IsNil() {
			ht := hv.Table()
			if ht == nil {
				Errorf("http.server.%s: response.headers must be a table of strings", name)
			}
			for k, hval, ok := ht.Next(Nil); ok; k, hval, ok = ht.Next(k) {
				if !k.IsString() || !hval.IsString() {
					Errorf("http.server.%s: response.headers must map strings to strings", name)
				}
				header.Set(k.Str(), hval.Str())
			}
		}
		body := ""
		if bv := opts.Get(String("body")); !bv.IsNil() {
			if !bv.IsString() {
				Errorf("http.server.%s: response.body must be a string (or nil for an empty body)", name)
			}
			body = bv.Str()
		}
		return serveResponse{status: status, header: header, body: []byte(body)}, true
	}
	return serveResponse{}, false
}

// httpServerClose stops the server: accepting ends, waiting and active
// connections are released, and a script blocked in srv:next gets nil,
// "closed". Closing twice is fine.
func (s *httpServer) httpServerClose(_ *Env, _ []Value) []Value {
	s.close()
	return []Value{True}
}
