package lug

import (
	"os"
	"strings"

	"github.com/pulseaiclub/lug/internal/parser"
	"github.com/pulseaiclub/lug/internal/types"
)

// Type checking.
//
// lug embeds a gradual type system: type annotations are optional syntax, and
// Check reports where a value does not hold the type it was given. Nothing is
// executed during checking. Default compilation uses the same analysis as a
// mandatory compile gate.
//
//	for _, e := range errs {
//		fmt.Printf("%s:%d: %s\n", name, e.Line, e.Msg)
//	}
//
// Unannotated code flows as any and never errors: only annotated code can fail
// a check, which keeps existing Lua programs clean.

// TypeError is one type error at a source line.
type TypeError = types.Error

// TypedCompileError exposes checker diagnostics from strict Compile.
type TypedCompileError struct {
	Errors []TypeError
}

func (e *TypedCompileError) Error() string {
	if len(e.Errors) == 0 {
		return "lug: typed compilation failed"
	}
	messages := make([]string, len(e.Errors))
	for i := range e.Errors {
		messages[i] = e.Errors[i].Error()
	}
	return "lug: typed compilation failed: " + strings.Join(messages, "; ")
}

// CheckString parses and type-checks Lua source without running it. A parse
// error comes back as the error return; otherwise the result lists the type
// errors in source order.
func CheckString(source, name string) ([]TypeError, error) {
	file, err := parser.Parse([]byte(source), name)
	if err != nil {
		return nil, err
	}
	return types.Check(file, name), nil
}

// CheckFile reads, parses and type-checks a Lua file without running it.
func CheckFile(path string) ([]TypeError, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return CheckString(string(data), "@"+path)
}

// TypeCheck reports retained analysis diagnostics for a compiled script.
// Strictly compiled scripts have no diagnostics because they passed the gate;
// unchecked scripts are analyzed from their stored AST.
func (s *Script) TypeCheck() []TypeError {
	if s.diagnostics != nil {
		return append([]TypeError(nil), s.diagnostics...)
	}
	if s.file == nil {
		return nil
	}
	return types.Check(s.file, s.name)
}
