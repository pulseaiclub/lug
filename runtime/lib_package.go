package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const defaultPackagePath = "./?.lua;./?/init.lua"

// installPackage creates the Lua package tables and require function. It is
// kept separate from the load/dofile functions because package state belongs
// to one Env and must not be shared between environments.
func installPackage(e *Env) {
	pkg := NewTable()
	pkg.Set(String("loaded"), TableVal(NewTable()))
	pkg.Set(String("preload"), TableVal(NewTable()))
	pkg.Set(String("path"), String(defaultPackagePath))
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

// baseRequire implements require(name) for package.preload and Lua source
// files. A module is loaded once per Env and its first return value is cached;
// a module with no return value is cached as true.
func baseRequire(env *Env, args []Value) []Value {
	name, ok := strOf(Arg(args, 0))
	if !ok || name == "" {
		Errorf("bad argument #1 to 'require' (string expected, got %s)", Arg(args, 0).Type())
	}

	pkg := packageTable(env)
	loaded := pkg.Get(String("loaded")).Table()
	preload := pkg.Get(String("preload")).Table()
	if loaded == nil || preload == nil {
		ErrorString("package library is not initialized")
	}
	if cached := loaded.Get(String(name)); !cached.IsNil() {
		return []Value{cached}
	}

	var (
		fn      Fn
		loadErr error
	)
	if candidate := preload.Get(String(name)); !candidate.IsNil() {
		if candidate.Closure() == nil && MetaOf(candidate) == nil {
			Errorf("package.preload[%q] is not callable", name)
		}
		if c := candidate.Closure(); c != nil {
			fn = c.Fn
		} else {
			fn = func(e *Env, a []Value) []Value { return Call(e, candidate, a) }
		}
	} else {
		fn, _, loadErr = findPackage(env, name)
		if loadErr != nil {
			Error(String(loadErr.Error()))
		}
	}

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
	var b strings.Builder
	fmt.Fprintf(&b, "module %q not found:", name)
	for _, candidate := range tried {
		fmt.Fprintf(&b, "\n\tno file %q", candidate)
	}
	return nil, "", fmt.Errorf("%s", b.String())
}
