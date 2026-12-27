package runtime

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const defaultPackagePath = "./?.lua;./?/init.lua"

// packageConfig mirrors Lua 5.4's package.config for this interpreter:
// directory separator, path separator, wildcard, and the "no all-in-one
// marker" fields scripts sometimes read.
var packageConfig = strings.Join([]string{
	string(filepath.Separator),
	";",
	"?",
	"!",
	"-",
}, "\n") + "\n"

// installPackage creates the Lua package tables and require function. It is
// kept separate from the load/dofile functions because package state belongs
// to one Env and must not be shared between environments.
func installPackage(e *Env) {
	pkg := NewTable()
	pkg.Set(String("loaded"), TableVal(NewTable()))
	pkg.Set(String("preload"), TableVal(NewTable()))
	pkg.Set(String("path"), String(defaultPackagePath))
	pkg.Set(String("config"), String(packageConfig))
	searchers := NewTable()
	searchers.Set(Int(1), NewClosure(preloadSearcher, "package.searchers.preload"))
	searchers.Set(Int(2), NewClosure(fileSearcher, "package.searchers.file"))
	pkg.Set(String("searchers"), TableVal(searchers))
	e.Set("package", TableVal(pkg))
	reg(e, "require", baseRequire)
}

func packageTable(e *Env) *Table {
	v := e.Get("package")
	if t := v.Table(); t != nil {
		return t
	}
	ErrorString("package library is not installed")
	return nil
}

// baseRequire implements require(name): the package.searchers chain (the
// preload table, then Lua source files on package.path — plus any searcher a
// library or host appended). A module is loaded once per Env and its first
// return value is cached; a module with no return value is cached as true.
func baseRequire(env *Env, args []Value) []Value {
	name, ok := strOf(Arg(args, 0))
	if !ok || name == "" {
		Errorf("bad argument #1 to 'require' (string expected, got %s)", Arg(args, 0).Type())
	}

	pkg := packageTable(env)
	loaded := pkg.Get(String("loaded")).Table()
	if loaded == nil {
		ErrorString("package library is not initialized")
	}
	if cached := loaded.Get(String(name)); !cached.IsNil() {
		return []Value{cached}
	}

	fn := runSearchers(env, pkg, name)

	// Mark the module while it is executing. This prevents an accidental
	// recursive require from repeatedly reading the same file. A failed load
	// removes the marker so a later require can retry it.
	loaded.Set(String(name), True)
	var rets []Value
	if err := Protect(func() { rets = fn(env, []Value{String(name)}) }); err != nil {
		loaded.Set(String(name), Nil)
		Error(err.Value)
	}
	result := True
	if len(rets) > 0 && !rets[0].IsNil() {
		result = rets[0]
	}
	loaded.Set(String(name), result)
	return []Value{result}
}

// runSearchers walks package.searchers: each searcher is called with the
// module name and returns a loader, or nil plus a message describing what it
// tried. The messages of the failed searchers form the not-found error.
func runSearchers(env *Env, pkg *Table, name string) Fn {
	searchers := pkg.Get(String("searchers")).Table()
	if searchers == nil {
		ErrorString("package.searchers is not a table")
	}
	var tried []string
	for i := int64(1); ; i++ {
		searcher := searchers.Get(Int(i))
		if searcher.IsNil() {
			break
		}
		if searcher.Closure() == nil && MetaOf(searcher) == nil {
			Errorf("package.searchers[%d] is not callable", i)
		}
		rets := Call(env, searcher, []Value{String(name)})
		var loader Value
		if len(rets) > 0 {
			loader = rets[0]
		}
		if !loader.IsNil() {
			if loader.Closure() == nil && MetaOf(loader) == nil {
				Errorf("package.searchers[%d] returned a non-callable loader for %q", i, name)
			}
			if c := loader.Closure(); c != nil {
				return c.Fn
			}
			return func(e *Env, a []Value) []Value { return Call(e, loader, a) }
		}
		if len(rets) > 1 {
			if msg, ok := strOf(rets[1]); ok && msg != "" {
				tried = append(tried, msg)
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "module %q not found:", name)
	for _, msg := range tried {
		fmt.Fprintf(&b, "\n%s", msg)
	}
	Error(String(b.String()))
	return nil
}

// preloadSearcher resolves the module through package.preload.
func preloadSearcher(env *Env, args []Value) []Value {
	name, _ := strOf(Arg(args, 0))
	preload := packageTable(env).Get(String("preload")).Table()
	if preload == nil {
		return []Value{Nil} // package.preload replaced by script code: nothing to offer
	}
	candidate := preload.Get(String(name))
	if candidate.IsNil() {
		return []Value{Nil}
	}
	if candidate.Closure() == nil && MetaOf(candidate) == nil {
		Errorf("package.preload[%q] is not callable", name)
	}
	if c := candidate.Closure(); c != nil {
		return []Value{NewClosure(c.Fn, "package.preload[\""+name+"\"]")}
	}
	return []Value{candidate}
}

// notFoundError is the file searcher's miss: the list of files it tried,
// which becomes the require error's body.
type notFoundError struct {
	tried []string
}

func (e *notFoundError) Error() string {
	var b strings.Builder
	for i, candidate := range e.tried {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "\tno file %q", candidate)
	}
	return b.String()
}

// fileSearcher loads the module from package.path. It returns the loader, or
// nil plus the "no file ..." lines; a file that exists but fails to compile
// is a hard error, not a retry.
func fileSearcher(env *Env, args []Value) []Value {
	name, _ := strOf(Arg(args, 0))
	fn, _, err := findPackage(env, name)
	if err != nil {
		var miss *notFoundError
		if errors.As(err, &miss) {
			return []Value{Nil, String(miss.Error())}
		}
		Error(String(err.Error()))
	}
	return []Value{NewClosure(fn, "file")}
}

func findPackage(env *Env, name string) (Fn, string, error) {
	if env.loader == nil {
		return nil, "", fmt.Errorf("module %q cannot be loaded: no Lua loader is installed", name)
	}
	pkg := packageTable(env)
	pathValue := pkg.Get(String("path"))
	path, ok := strOf(pathValue)
	if !ok {
		return nil, "", fmt.Errorf("package.path must be a string, got %s", pathValue.Type())
	}
	modulePath := filepath.FromSlash(strings.ReplaceAll(name, ".", "/"))
	var tried []string
	for _, pattern := range strings.Split(path, ";") {
		if pattern == "" {
			continue
		}
		candidate := strings.ReplaceAll(pattern, "?", modulePath)
		candidate = filepath.Clean(candidate)
		tried = append(tried, candidate)
		data, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		chunk := "@" + candidate
		fn, err := env.loader(string(data), chunk)
		if err != nil {
			return nil, "", fmt.Errorf("error loading module %q from file %q: %v", name, candidate, err)
		}
		return fn, chunk, nil
	}
	if len(tried) == 0 {
		return nil, "", fmt.Errorf("module %q not found: package.path is empty", name)
	}
	return nil, "", &notFoundError{tried: tried}
}
