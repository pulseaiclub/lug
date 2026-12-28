package lug

import (
	"os"

	"github.com/pulseaiclub/lug/internal/types"
)

// Type checking.
//
// lug embeds a gradual type system: type annotations are
// optional syntax the interpreter erases, and Check reports where a value
// does not hold the type it was given. Nothing is executed — checking is a
// separate pass over the parsed file, so a script that checks with errors
// still runs exactly as before.
//
//	s, _ := lug.CompileString(src)
//	for _, e := range s.TypeCheck() {
//		fmt.Printf("%s:%d: %s\n", name, e.Line, e.Msg)
//	}
//
// Unannotated code flows as any and never errors: only annotated code can
// fail a check, which keeps existing Lua programs clean.

// TypeError is one type error at a source line.
type TypeError = types.Error

// CheckString parses and type-checks Lua source without running it. A parse
// error comes back as the error return; otherwise the result lists the type
// errors in source order.
func CheckString(source, name string) ([]TypeError, error) {
	s, err := Compile(source, name)
	if err != nil {
		return nil, err
	}
	return s.TypeCheck(), nil
}

// CheckFile reads, parses and type-checks a Lua file without running it.
func CheckFile(path string) ([]TypeError, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return CheckString(string(data), "@"+path)
}

// TypeCheck reports the type errors of a compiled script. Compiling already
// parsed the source, so checking adds only the analysis pass; the script is
// never executed and its run-time behavior is unaffected by annotations.
func (s *Script) TypeCheck() []TypeError {
	return s.prog.TypeCheck()
}
