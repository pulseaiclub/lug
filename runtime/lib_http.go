package runtime

import (
	"bufio"
	"context"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// installHTTP registers the "http" library: a buffered request (http.request),
// a streaming response (http.open, whose response reads chunks with read,
// lines or sse), a Server-Sent Events convenience (http.sse) for streaming
// model APIs, and a local server (http.serve) for callback and webhook
// endpoints.
//
// Requests follow the Env's context (Env.SetContext), so a host cancels an
// in-flight request or stream by cancelling that context. A host that does not
// want scripts to reach the network removes the global after New:
//
//	env.Set("http", lug.Nil)
func installHTTP(e *Env) {
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "http."+name)) }
	reg("request", httpRequest)
	reg("open", httpOpen)
	reg("sse", httpSSE)
	reg("serve", httpServeFn)
	e.Set("http", TableVal(lib))
}

const (
	// httpDefaultTimeout bounds a buffered request end to end, and the wait
	// for a streaming response's head; an open stream has no total limit.
	httpDefaultTimeout = 60 * time.Second
	// httpErrorSnippet is how much of a response body an error message quotes
	// (a misconfigured endpoint often answers 200 with a JSON error, or 4xx
	// with a reason).
	httpErrorSnippet = 8 * 1024
	// httpMaxRead caps one res:read(n)'s allocation, so a typo cannot ask for
	// gigabytes.
	httpMaxRead = 64 << 20
)

// httpOptions is a parsed options table. headers keys are lowercased; the
// body is already encoded (json option included).
type httpOptions struct {
	url        string
	method     string
	headers    map[string]string
	body       string
	hasBody    bool
	timeout    time.Duration
	timeoutSec float64
	onEvent    Value // http.sse's callback when given as options.on_event
}

// parseHTTPOptions reads the shared options table of http.request, http.open
// and http.sse. The default method is GET, or POST once a body is given.
func parseHTTPOptions(name string, args []Value) httpOptions {
	out := httpOptions{timeout: httpDefaultTimeout, timeoutSec: 60}
	v := Arg(args, 0)
	if v.Table() == nil {
		Errorf("bad argument #1 to '%s' (options table expected, got %s)", name, v.Type())
	}
	opts := v.Table()

	u := opts.Get(String("url"))
	if !u.IsString() || u.Str() == "" {
		Errorf("%s: options.url is required", name)
	}
	out.url = u.Str()

	if m := opts.Get(String("method")); !m.IsNil() {
		if !m.IsString() || m.Str() == "" {
			Errorf("%s: options.method must be a non-empty string", name)
		}
		out.method = strings.ToUpper(m.Str())
	}

	if h := opts.Get(String("headers")); !h.IsNil() {
		ht := h.Table()
		if ht == nil {
			Errorf("%s: options.headers must be a table of strings", name)
		}
		out.headers = make(map[string]string)
		for k, hv, ok := ht.Next(Nil); ok; k, hv, ok = ht.Next(k) {
			if !k.IsString() {
				Errorf("%s: options.headers keys must be strings, got %s", name, k.Type())
			}
			if !hv.IsString() {
				Errorf("%s: options.headers[%q] must be a string, got %s", name, k.Str(), hv.Type())
			}
			out.headers[strings.ToLower(k.Str())] = hv.Str()
		}
	}

	body := opts.Get(String("body"))
	jsonBody := opts.Get(String("json"))
	if !body.IsNil() && !jsonBody.IsNil() {
		Errorf("%s: give options.body or options.json, not both", name)
	}
	switch {
	case !body.IsNil():
		if !body.IsString() {
			Errorf("%s: options.body must be a string (use options.json for a table)", name)
		}
		out.body = body.Str()
		out.hasBody = true
	case !jsonBody.IsNil():
		out.body = encodeJSON(jsonBody)
		out.hasBody = true
		if _, set := out.headers["content-type"]; !set {
			if out.headers == nil {
				out.headers = make(map[string]string)
			}
			out.headers["content-type"] = "application/json"
		}
	}
	if out.method == "" {
		out.method = http.MethodGet
		if out.hasBody {
			out.method = http.MethodPost
		}
	}

	if t := opts.Get(String("timeout")); !t.IsNil() {
		f, ok := ToNumber(t)
		ns := f * float64(time.Second)
		if !ok || !(ns > 0 && ns < float64(math.MaxInt64)) {
			Errorf("%s: options.timeout must be a positive number of seconds", name)
		}
		out.timeout = time.Duration(ns)
		out.timeoutSec = f
	}
	out.onEvent = opts.Get(String("on_event"))
	return out
}

// newHTTPRequest builds the request from parsed options.
func newHTTPRequest(ctx context.Context, o httpOptions) (*http.Request, error) {
	var body io.Reader
	if o.hasBody {
		body = strings.NewReader(o.body)
	}
	req, err := http.NewRequestWithContext(ctx, o.method, o.url, body)
	if err != nil {
		return nil, err
	}
	for k, v := range o.headers {
		if k == "host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	return req, nil
}

// httpFail raises the Lua error for a failed exchange, naming the timeout when
// that is what went wrong.
func httpFail(name string, o httpOptions, base context.Context, err error) {
	if base.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		Errorf("%s: timed out after %ss: %v", name, formatSeconds(o.timeoutSec), err)
	}
	Errorf("%s: %v", name, err)
}

func formatSeconds(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }

// httpRequest performs a buffered request: the whole body is read before it
// returns {status, status_text, headers, body}. HTTP statuses above 299 are
// responses, not errors; only transport failures and cancellation raise.
func httpRequest(env *Env, args []Value) []Value {
	o := parseHTTPOptions("http.request", args)
	base, release := env.operationContext()
	defer release()
	ctx, cancel := context.WithTimeout(base, o.timeout)
	defer cancel()
	req, err := newHTTPRequest(ctx, o)
	if err != nil {
		Errorf("http.request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		httpFail("http.request", o, base, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		httpFail("http.request", o, base, err)
	}
	t := responseMeta(resp)
	t.Set(String("body"), String(string(body)))
	return []Value{TableVal(t)}
}

// httpOpen performs the request and returns the response with its body unread:
// the table carries status, status_text and headers, and the methods read,
// lines, sse and close. The timeout bounds only the wait for the response head;
// the stream itself runs until it ends, the Env context is cancelled, or the
// script closes it.
func httpOpen(env *Env, args []Value) []Value {
	o := parseHTTPOptions("http.open", args)
	resp, body := openHTTPStream("http.open", env, o)
	return []Value{TableVal(streamResponseTable(resp, body))}
}

// openHTTPStream sends the request and hands back the unread response. The
// returned body owns the request's context: releasing the body cancels it.
func openHTTPStream(name string, env *Env, o httpOptions) (*http.Response, *httpBody) {
	ctx, cancel := env.operationContext()
	opened := false
	defer func() {
		if !opened {
			cancel()
		}
	}()
	req, err := newHTTPRequest(ctx, o)
	if err != nil {
		Errorf("%s: %v", name, err)
	}
	timer := time.AfterFunc(o.timeout, cancel)
	defer timer.Stop()
	resp, err := http.DefaultClient.Do(req)
	if !timer.Stop() {
		// The head timer fired (or is firing): cancel before closing the body.
		cancel()
		if err == nil {
			_ = resp.Body.Close()
		}
		Errorf("%s: timed out after %ss waiting for the response", name, formatSeconds(o.timeoutSec))
	}
	if err != nil {
		Errorf("%s: %v", name, err)
	}
	opened = true
	return resp, &httpBody{body: resp.Body, cancel: cancel}
}

// httpSSE streams a Server-Sent Events response, calling on_event for every
// event until the stream ends or on_event returns false. A non-2xx status or a
// content type other than text/event-stream raises with a snippet of the body,
// which is what a wrong URL or a bad key usually answers with.
func httpSSE(env *Env, args []Value) []Value {
	o := parseHTTPOptions("http.sse", args)
	cb := Arg(args, 1)
	if cb.IsNil() {
		cb = o.onEvent
	}
	if cb.closure() == nil {
		Errorf("http.sse: on_event must be a function (pass it as the second argument or as options.on_event)")
	}
	resp, body := openHTTPStream("http.sse", env, o)
	defer body.release()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		snippet := snippetSuffix(resp.Body)
		body.release()
		Errorf("http.sse: HTTP %s%s", resp.Status, snippet)
	}
	if mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mediaType != "text/event-stream" {
		contentType := resp.Header.Get("Content-Type")
		snippet := snippetSuffix(resp.Body)
		body.release()
		Errorf("http.sse: content-type is %q, want text/event-stream%s", contentType, snippet)
	}
	stream := &sseReader{reader: body.bufio(), body: body}
	for {
		event := stream.next()
		if event.IsNil() {
			break
		}
		if rets := Call(env, cb, []Value{event}); stopped(rets) {
			break
		}
	}
	return []Value{TableVal(responseMeta(resp))}
}

// snippetSuffix reads a bounded piece of a response body for an error message.
func snippetSuffix(body io.Reader) string {
	data, _ := io.ReadAll(io.LimitReader(body, httpErrorSnippet))
	text := strings.TrimSpace(string(data))
	if text == "" {
		return ""
	}
	if len(data) >= httpErrorSnippet {
		text += "…"
	}
	return ": " + text
}

// stopped reports whether an event callback returned false to end the stream.
func stopped(rets []Value) bool {
	return len(rets) > 0 && rets[0].Kind() == KindBool && !rets[0].BoolVal()
}

// responseMeta is the status/headers part shared by every response table.
func responseMeta(resp *http.Response) *Table {
	t := NewTable()
	t.Set(String("status"), Int(int64(resp.StatusCode)))
	t.Set(String("status_text"), String(statusText(resp.Status)))
	t.Set(String("headers"), TableVal(responseHeaders(resp.Header)))
	return t
}

// statusText trims "200 OK" to "OK".
func statusText(status string) string {
	if i := strings.IndexByte(status, ' '); i >= 0 {
		return status[i+1:]
	}
	return ""
}

// responseHeaders maps a response's headers to a table. Names are stored
// lowercased, and a meta __index lowers a lookup miss, so case does not matter
// on either side: res.headers["Content-Type"] and res.headers["content-type"]
// are the same entry. Repeated headers are joined with ", ".
func responseHeaders(h http.Header) *Table {
	t := NewTableCap(0, len(h))
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t.Set(String(strings.ToLower(name)), String(strings.Join(h[name], ", ")))
	}
	meta := NewTable()
	meta.Set(String("__index"), NewClosure(func(env *Env, args []Value) []Value {
		key := Arg(args, 1)
		if !key.IsString() {
			return []Value{Nil}
		}
		return []Value{t.Get(String(strings.ToLower(key.Str())))}
	}, "headers.__index"))
	t.SetMetatable(meta)
	return t
}

// streamResponseTable builds what http.open returns: the response fields plus
// the body methods. Each method takes the response as its first argument when
// called with a colon, and works bare too, like Go methods on userdata.
func streamResponseTable(resp *http.Response, body *httpBody) *Table {
	t := responseMeta(resp)
	method := func(name string, fn Fn) {
		t.Set(String(name), NewClosure(func(env *Env, args []Value) []Value {
			if len(args) > 0 && args[0].Table() == t {
				args = args[1:]
			}
			return fn(env, args)
		}, "http.response."+name))
	}
	method("read", body.read)
	method("lines", body.lines)
	method("sse", body.sse)
	method("close", body.close)
	return t
}

// httpBody is the unread body of an http.open response. One Env runs on one
// goroutine, so the body needs no locking: reads, iterators and close run in
// the Lua call that owns it.
type httpBody struct {
	body     io.ReadCloser
	cancel   context.CancelFunc
	reader   *bufio.Reader
	released bool // underlying body closed; further reads raise unless eof
	eof      bool // fully drained; reads return ""
}

// open reports whether a read may proceed: false at end of body, an error
// after close.
func (b *httpBody) open() bool {
	if b.eof {
		return false
	}
	if b.released {
		Errorf("http: the response body is closed")
	}
	return true
}

// bufio returns the shared buffered reader, so read, lines and sse see the
// same byte stream if a script mixes them.
func (b *httpBody) bufio() *bufio.Reader {
	if b.reader == nil {
		b.reader = bufio.NewReaderSize(b.body, 64*1024)
	}
	return b.reader
}

// end marks the body drained and releases the connection.
func (b *httpBody) end() {
	b.eof = true
	b.release()
}

// release closes the body and cancels the request's context.
func (b *httpBody) release() {
	if b.released {
		return
	}
	b.released = true
	_ = b.body.Close()
	b.cancel()
}

// read implements res:read(): the rest of the body as a string. res:read(n)
// reads up to n bytes; "" means the body has ended.
func (b *httpBody) read(env *Env, args []Value) []Value {
	if !b.open() {
		return []Value{String("")}
	}
	if Arg(args, 0).IsNil() {
		data, err := io.ReadAll(b.bufio())
		if err != nil {
			b.release()
			Errorf("http: read: %v", err)
		}
		b.end()
		return []Value{String(string(data))}
	}
	n, ok := toInt64(Arg(args, 0))
	if !ok || n < 1 {
		Errorf("http: read size must be a positive integer")
	}
	if n > httpMaxRead {
		Errorf("http: read size %d is too large (at most %d bytes)", n, httpMaxRead)
	}
	buf := make([]byte, n)
	got, err := b.bufio().Read(buf)
	if got > 0 {
		if err != nil {
			b.end()
		}
		return []Value{String(string(buf[:got]))}
	}
	if err == io.EOF {
		b.end()
		return []Value{String("")}
	}
	if err != nil {
		b.release()
		Errorf("http: read: %v", err)
	}
	return []Value{String("")}
}

// lines implements res:lines(): an iterator over the body's lines, without
// their line endings. The body is released at the end of the stream.
func (b *httpBody) lines(env *Env, args []Value) []Value {
	if !b.open() {
		return []Value{emptyIterator("http.response.lines")}
	}
	reader := b.bufio()
	done := false
	return []Value{NewClosure(func(env *Env, args []Value) []Value {
		if done {
			return []Value{Nil}
		}
		line, err := reader.ReadString('\n')
		if err == nil {
			return []Value{String(trimLineEnding(line))}
		}
		if err == io.EOF {
			done = true
			b.end()
			if line != "" {
				return []Value{String(trimLineEnding(line))}
			}
			return []Value{Nil}
		}
		done = true
		b.release()
		Errorf("http: read: %v", err)
		return nil
	}, "http.response.lines")}
}

// sse implements res:sse(): an iterator over the body's Server-Sent Events,
// each a table {event, data, id?}. The body is released at the end.
func (b *httpBody) sse(env *Env, args []Value) []Value {
	if !b.open() {
		return []Value{emptyIterator("http.response.sse")}
	}
	stream := &sseReader{reader: b.bufio(), body: b}
	return []Value{NewClosure(func(env *Env, args []Value) []Value {
		return []Value{stream.next()}
	}, "http.response.sse")}
}

// close implements res:close(): release the connection before the body ends.
func (b *httpBody) close(env *Env, args []Value) []Value {
	b.release()
	return nil
}

func emptyIterator(name string) Value {
	return NewClosure(func(*Env, []Value) []Value { return []Value{Nil} }, name)
}

func trimLineEnding(line string) string {
	line = strings.TrimSuffix(line, "\n")
	return strings.TrimSuffix(line, "\r")
}

// sseReader parses a Server-Sent Events stream one event at a time. Events end
// at a blank line; data lines accumulate and join with "\n"; comments (:...)
// and unknown fields are ignored; an event still pending at end of stream is
// dispatched rather than dropped. The id persists across events, as the EventSource
// protocol says.
type sseReader struct {
	reader *bufio.Reader
	body   *httpBody
	event  string
	data   []string
	id     string
	done   bool
}

// next returns the next event table, or nil at the end of the stream, and
// raises on a read error or cancellation.
func (s *sseReader) next() Value {
	for {
		if s.done {
			return Nil
		}
		raw, err := s.reader.ReadString('\n')
		eof := errors.Is(err, io.EOF)
		if err != nil && !eof {
			s.end()
			Errorf("http: read: %v", err)
		}
		line := trimLineEnding(raw)
		switch {
		case line != "":
			s.feed(line)
		case !eof:
			// A blank line dispatches; a stream that closes right after a
			// blank line just yields nothing more.
			if event := s.dispatch(); !event.IsNil() {
				return event
			}
			continue
		}
		if eof {
			event := s.dispatch()
			s.end()
			return event
		}
	}
}

func (s *sseReader) feed(line string) {
	if strings.HasPrefix(line, ":") { // comment
		return
	}
	field, value, found := strings.Cut(line, ":")
	if found {
		value = strings.TrimPrefix(value, " ") // one optional space after the colon
	}
	switch field {
	case "event":
		s.event = value
	case "data":
		s.data = append(s.data, value)
	case "id":
		s.id = value
	}
}

// dispatch turns the pending fields into a table, or nil when no data line was
// seen; an event name defaults to "message".
func (s *sseReader) dispatch() Value {
	if len(s.data) == 0 {
		s.event = ""
		return Nil
	}
	n := 2
	if s.id != "" {
		n++
	}
	event := NewTableCap(0, n)
	name := s.event
	if name == "" {
		name = "message"
	}
	event.Set(String("event"), String(name))
	event.Set(String("data"), String(strings.Join(s.data, "\n")))
	if s.id != "" {
		event.Set(String("id"), String(s.id))
	}
	s.event = ""
	clear(s.data)
	s.data = s.data[:0]
	return TableVal(event)
}

func (s *sseReader) end() {
	if s.done {
		return
	}
	s.done = true
	s.body.end()
}
