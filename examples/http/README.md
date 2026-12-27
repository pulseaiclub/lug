# http library example

`main.go` starts a local HTTP server on a port the OS picks and runs
`main.lua` against it, so the example makes no real network calls.

The script covers every way to talk HTTP from Lua:

- `http.request` — a buffered GET and a JSON POST (`options.json` encodes the
  table and implies `POST`)
- `http.sse` — Server-Sent Events in one call, with an `on_event` callback
- `http.open` + `res:sse()` — the stream read by hand, closed early

Run it from the repository root:

```sh
go run ./examples/http
```
