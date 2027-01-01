package lug_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pulseaiclub/lug"
)

// runLua runs src in env and fails the test on any Lua error.
func runLua(t *testing.T, env *lug.Env, src string) []lug.Value {
	t.Helper()
	rets, err := lug.DoString(env, src)
	if err != nil {
		t.Fatalf("DoString: %v\n--- script ---\n%s", err, src)
	}
	return rets
}

func luaString(t *testing.T, v lug.Value) string {
	t.Helper()
	s, ok := lug.AsString(v)
	if !ok {
		t.Fatalf("got %s, want a string", v.Type())
	}
	return s
}

func TestJSONLibraryFromLua(t *testing.T) {
	env := lug.New()
	rets := runLua(t, env, `
		local payload = { model = "m", stream = true, tools = json.array() }
		local text = json.encode(payload)
		local back = json.decode(text)
		local list = json.decode("[1, null, {\"k\": \"v\"}]")
		return text, back.model, back.stream, #back.tools, list[1], list[2] == json.null, list[3].k,
			json.encode(json.null), tostring(json.null)
	`)
	if got := luaString(t, rets[0]); got != `{"model":"m","stream":true,"tools":[]}` {
		t.Fatalf("json.encode = %s", got)
	}
	if got := luaString(t, rets[1]); got != "m" {
		t.Fatalf("back.model = %q, want m", got)
	}
	if got, ok := lug.AsBool(rets[2]); !ok || !got {
		t.Fatalf("back.stream = %v, want true", rets[2])
	}
	if got, ok := lug.AsFloat(rets[3]); !ok || got != 0 {
		t.Fatalf("#back.tools = %v, want 0", rets[3])
	}
	if got, ok := lug.AsFloat(rets[4]); !ok || got != 1 {
		t.Fatalf("list[1] = %v, want 1", rets[4])
	}
	if got, ok := lug.AsBool(rets[5]); !ok || !got {
		t.Fatalf("list[2] == json.null = %v, want true", rets[5])
	}
	if got := luaString(t, rets[6]); got != "v" {
		t.Fatalf("list[3].k = %q, want v", got)
	}
	if got := luaString(t, rets[7]); got != "null" {
		t.Fatalf("json.encode(json.null) = %q, want null", got)
	}
	if got := luaString(t, rets[8]); got != "null" {
		t.Fatalf("tostring(json.null) = %q, want null", got)
	}

	// Errors are catchable Lua errors carrying the position.
	rets = runLua(t, env, `
		local ok, err = pcall(json.decode, "{\n  \"a\": }")
		return ok, err
	`)
	if ok, _ := lug.AsBool(rets[0]); ok {
		t.Fatal("json.decode of bad text did not fail")
	}
	if msg := luaString(t, rets[1]); !strings.Contains(msg, "json.decode:") || !strings.Contains(msg, "line 2") {
		t.Fatalf("json.decode error = %q, want the json.decode prefix and a line number", msg)
	}
}

func TestBase64AndURLLibrariesFromLua(t *testing.T) {
	env := lug.New()
	rets := runLua(t, env, `
		return base64.encode("hi"),
			base64.decode("aGk="),
			base64.url_encode(string.char(251, 255)),
			base64.url_decode("-_8") == string.char(251, 255),
			url.escape("a b/c"),
			url.unescape("a%20b%2Fc"),
			url.query{ b = "x y", a = "1", list = {"p", "q"} },
			url.parse_query("x=1&y=a+b").y,
			url.parse("https://api.example.com:8443/v1/chat?x=1").port
	`)
	if ok, _ := lug.AsBool(rets[3]); !ok {
		t.Fatal("base64.url_decode did not round-trip bytes")
	}
	want := map[int]string{
		0: "aGk=", 1: "hi", 2: "-_8", 4: "a%20b%2Fc", 5: "a b/c",
		6: "a=1&b=x+y&list=p&list=q", 7: "a b", 8: "8443",
	}
	for i, w := range want {
		if got := luaString(t, rets[i]); got != w {
			t.Fatalf("result %d = %q, want %q", i, got, w)
		}
	}
}

// sseFrames is the OpenAI-style stream the http tests serve: a comment, two
// content chunks, a usage chunk, and the [DONE] sentinel.
var sseFrames = []string{
	": keepalive\n\n",
	"data: {\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n\n",
	"data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\n",
	"data: {\"choices\":[],\"usage\":{\"total_tokens\":3}}\n\n",
	"data: [DONE]\n\n",
}

func sseServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, frame := range sseFrames {
			_, _ = fmt.Fprint(w, frame)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestHTTPRequestFromLua(t *testing.T) {
	env := lug.New()
	type seen struct{ method, contentType, body string }
	requests := make(chan seen, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- seen{r.Method, r.Header.Get("Content-Type"), string(body)}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"answer":42}`)
	}))
	defer server.Close()

	env.Set("URL", lug.String(server.URL))
	rets := runLua(t, env, `
		local res = http.request{
			url = URL .. "/chat",
			headers = { ["X-Token"] = "t" },
			json = { question = "life" },
		}
		return res.status, res.headers["Content-Type"], json.decode(res.body).answer
	`)
	if got, _ := lug.AsFloat(rets[0]); got != 200 {
		t.Fatalf("status = %v, want 200", rets[0])
	}
	if got := luaString(t, rets[1]); got != "application/json" {
		t.Fatalf("headers[Content-Type] = %q, want application/json", got)
	}
	if got, _ := lug.AsFloat(rets[2]); got != 42 {
		t.Fatalf("json.decode(res.body).answer = %v, want 42", rets[2])
	}
	got := <-requests
	if got.method != "POST" || got.contentType != "application/json" || got.body != `{"question":"life"}` {
		t.Fatalf("server saw %+v", got)
	}

	// pcall turns a transport failure into a catchable error.
	env.Set("DEAD", lug.String("http://127.0.0.1:1"))
	rets = runLua(t, env, `
		local ok, err = pcall(http.request, { url = DEAD })
		return ok, err
	`)
	if ok, _ := lug.AsBool(rets[0]); ok {
		t.Fatal("http.request to an unreachable address did not fail")
	}
	if msg := luaString(t, rets[1]); !strings.HasPrefix(msg, "http.request:") {
		t.Fatalf("http.request error = %q, want the http.request prefix", msg)
	}
}

func TestHTTPStreamingFromLua(t *testing.T) {
	env := lug.New()
	server := sseServer(t)
	env.Set("URL", lug.String(server.URL))

	// res:sse() as a generic-for iterator, with a break that leaves the body
	// to be closed by the script.
	rets := runLua(t, env, `
		local out = {}
		local res = http.open{ url = URL }
		for ev in res:sse() do
			if ev.data == "[DONE]" then break end
			local chunk = json.decode(ev.data)
			local choice = chunk.choices[1]
			local delta = choice and choice.delta
			if delta and delta.content then out[#out + 1] = delta.content end
		end
		res:close()
		return table.concat(out), res.status
	`)
	if got := luaString(t, rets[0]); got != "hello" {
		t.Fatalf("streamed content = %q, want hello", got)
	}
	if got, _ := lug.AsFloat(rets[1]); got != 200 {
		t.Fatalf("status = %v, want 200", rets[1])
	}

	// http.sse calls the callback per event and stops when it returns false.
	rets = runLua(t, env, `
		local out = {}
		http.sse({ url = URL, json = { stream = true } }, function(ev)
			if ev.data == "[DONE]" then return false end
			local chunk = json.decode(ev.data)
			local choice = chunk.choices[1]
			if choice and choice.delta and choice.delta.content then
				out[#out + 1] = choice.delta.content
			end
			return true
		end)
		return table.concat(out)
	`)
	if got := luaString(t, rets[0]); got != "hello" {
		t.Fatalf("http.sse content = %q, want hello", got)
	}

	// res:read(n) and res:lines() read the body by chunks and by lines.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "one\ntwo\nthree")
	}))
	defer plain.Close()
	env.Set("PLAIN", lug.String(plain.URL))
	rets = runLua(t, env, `
		local res = http.open{ url = PLAIN }
		local first = res:read(4)
		local rest = res:read()

		local other = http.open{ url = PLAIN }
		local lines = {}
		for line in other:lines() do lines[#lines + 1] = line end
		return first, rest, table.concat(lines, "|")
	`)
	if got := luaString(t, rets[0]); got != "one\n" {
		t.Fatalf("res:read(4) = %q", got)
	}
	if got := luaString(t, rets[1]); got != "two\nthree" {
		t.Fatalf("res:read() = %q", got)
	}
	if got := luaString(t, rets[2]); got != "one|two|three" {
		t.Fatalf("res:lines() = %q", got)
	}

	// A non-SSE answer to http.sse names the content type and quotes the body.
	notSSE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"error":"wrong endpoint"}`)
	}))
	defer notSSE.Close()
	env.Set("NOTSSE", lug.String(notSSE.URL))
	rets = runLua(t, env, `
		local ok, err = pcall(http.sse, { url = NOTSSE }, function() end)
		return ok, err
	`)
	if ok, _ := lug.AsBool(rets[0]); ok {
		t.Fatal("http.sse accepted a JSON response")
	}
	msg := luaString(t, rets[1])
	if !strings.Contains(msg, "text/event-stream") || !strings.Contains(msg, "wrong endpoint") {
		t.Fatalf("http.sse error = %q, want the content type and the body", msg)
	}
}
