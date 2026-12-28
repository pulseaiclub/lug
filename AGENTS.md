# lug

lug is a Go library that embeds Lua 5.4 syntax through a tree-walking interpreter, not a CLI.

## Build, test, and lint

Use Go 1.26.3 or newer (see `go.mod`). Run from the repository root:

- `go build ./...` — compile all packages and Go examples.
- `gofmt -l .` — expect no output. Run `gofmt -w` on files it lists.
- `go vet ./...` — run static checks.
- `go test ./...` — run the full suite.
- `go test -race ./...` — run with the race detector, as CI does.
- `go test -run Example .` — check `example_test.go` after public API changes.
- `go test ./internal/interp -bench . -run xxx` — report before/after numbers for performance changes.

## Project conventions

- Use only the Go standard library. Keep the module free of third-party dependencies.
- Keep the embedding API in `lug.go`, script loading and execution in `script.go`, and generic conversions in `generic.go`.
- Keep syntax changes in `internal/lexer`, `internal/ast`, and `internal/parser`; type annotations resolve in `internal/types` (the checker); implement evaluation in `internal/interp` and package management in `internal/pkgmgr`.
- Type annotations are erased at run time: `internal/interp` never reads them, and `internal/types` never evaluates anything. The checker must stay gradual — the golden-script corpus in `internal/types/check_test.go` may produce no type errors.
- Keep `runtime` independent of the AST and interpreter. Use its exported API from `internal/interp`. Wire the Lua loader in `script.go`.
- Implement Lua libraries in `runtime/lib_<name>.go` with `installX(*Env)`. Expose `XLibrary` in `runtime/libraries.go` and `lug.go`. Add it to `DefaultLibraries` only if enabled by default.
- Raise Lua errors with `Error`, `ErrorString`, or `Errorf` in `runtime` so `pcall` can catch them.
- Cover changes with a neighboring `*_test.go` or a numbered `internal/interp/testdata/NN_name.lua` script. Pair the script with `.want` for stdout or `.wanterr` for a runtime error substring.

## Things to avoid

- Do not assume Lua 5.4 integer storage. All Lua numbers are `float64`.
- Do not parallelize `TestGoldenScripts` subtests. The harness redirects process-wide `os.Stdout`.
- Do not add a code generation step or commit test binaries, `*.out`, or `coverage.*` files.
