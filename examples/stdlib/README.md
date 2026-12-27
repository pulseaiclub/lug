# standard library example

`main.go` runs `main.lua` in a full environment, so the example covers the
standard-library surface lug completes beyond Lua's own:

- `utf8` — byte length vs character length, codepoints, `char`, `offset`,
  and splitting characters with `utf8.charpattern`
- `string.pack`/`unpack`/`packsize` — binary records, with `hex` rendering
  the bytes
- `debug.traceback` — the call chain from inside a run, and as the usual
  `xpcall` handler
- `time` — millisecond timestamps and a short sleep
- `os` — `tmpname`, `rename`, `remove`

Run it from the repository root:

```sh
go run ./examples/stdlib
```
