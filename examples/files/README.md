# io library example

`main.go` creates a temporary directory, hands it to `main.lua` as the `work`
global, and deletes it afterwards, so the example makes no assumptions about
the working directory and leaves no files behind.

The script covers file handles and the os file helpers:

- `io.open` — write, flush, close, and the `nil, reason` result for a
  missing file
- read formats — `"l"`, `"n"` (including its clean failure on non-numbers),
  `"a"`, and end-of-file behavior
- `file:seek` and in-place patches through a `r+` handle
- `io.lines` vs `file:lines`
- `io.output` redirection with a restore, and `io.tmpfile`
- `os.rename` and `os.remove`

Run it from the repository root:

```sh
go run ./examples/files
```
