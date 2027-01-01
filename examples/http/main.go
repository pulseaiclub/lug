// Command http shows the http library working against a local server the host
// starts, so the example runs offline and deterministically. main.lua makes a
// buffered GET, a JSON POST, and reads a Server-Sent Events stream both ways:
// with http.sse and, by hand, with http.open plus res:sse().
package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"runtime"

	"github.com/pulseaiclub/lug"
)

func main() {
	// The server listens on a port chosen by the OS, and the script learns
	// the base URL through an ordinary global.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(serve)}
	go func() { _ = server.Serve(ln) }()
	defer func() { _ = server.Close() }()

	env := lug.New()
	env.Set("base_url", lug.String("http://"+ln.Addr().String()))

	script, err := lug.CompileFile(exampleScript())
	if err != nil {
		log.Fatal(err)
	}
	if _, err := script.Run(env); err != nil {
		log.Fatal(err)
	}
}

// exampleScript sits next to this file, so the example runs from any directory.
func exampleScript() string {
	_, this, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(this), "main.lua")
}

// serve answers the three routes main.lua calls.
func serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/hello":
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"message":"hello from Go"}`)
	case "/echo":
		// Echo the JSON body back untouched; the script decodes it.
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", r.Header.Get("Content-Type"))
		_, _ = w.Write(body)
	case "/events":
		events(w)
	default:
		http.NotFound(w, r)
	}
}

// events writes a Server-Sent Events stream: a comment, a named event, an
// event with three data lines, and a final event that tells the script to stop.
func events(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	flush := w.(http.Flusher).Flush
	send := func(name, data string) {
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
		flush()
	}
	_, _ = fmt.Fprint(w, ": a comment the parser ignores\n\n")
	flush()
	send("greet", "hello")
	send("count", "1\ndata: 2\ndata: 3")
	send("done", "bye")
}
