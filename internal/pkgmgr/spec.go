package pkgmgr

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/pulseaiclub/lug/internal/ast"
	"github.com/pulseaiclub/lug/internal/parser"
)

// luaTable is a table built by the safe evaluator. Insertion order is kept,
// so the derived data (lockfiles, module lists, version lists) is
// deterministic regardless of Go map iteration order.
type luaTable struct {
	keys []any
	vals map[any]any
}

func newLuaTable() *luaTable {
	return &luaTable{vals: map[any]any{}}
}

func normKey(k any) any {
	switch v := k.(type) {
	case int:
		return float64(v)
	default:
		return k
	}
}

func (t *luaTable) set(k any, v any) {
	k = normKey(k)
	if _, seen := t.vals[k]; !seen {
		t.keys = append(t.keys, k)
	}
	if v == nil {
		delete(t.vals, k)
		return
	}
	t.vals[k] = v
}

func (t *luaTable) get(k any) any {
	return t.vals[normKey(k)]
}

// evalError is the failure of the safe evaluator: the file used syntax the
// evaluator deliberately does not run (function calls, loops, ...).
type evalError struct {
	line int
	what string
}

func (e *evalError) Error() string {
	return fmt.Sprintf("line %d: %s is not allowed in a package manifest", e.line, e.what)
}

// luaEnv is one lexical scope of the safe evaluator.
type luaEnv struct {
	globals   map[string]any
	locals    map[string]any
	parent    *luaEnv
	returned  any
	sawReturn bool
}

func (e *luaEnv) lookup(name string) (any, bool) {
	for scope := e; scope != nil; scope = scope.parent {
		if scope.locals != nil {
			if v, ok := scope.locals[name]; ok {
				return v, true
			}
		}
	}
	if v, ok := e.globals[name]; ok {
		return v, true
	}
	return nil, false
}

func (e *luaEnv) define(name string, v any) {
	if e.locals == nil {
		e.locals = map[string]any{}
	}
	e.locals[name] = v
}

func (e *luaEnv) setGlobal(name string, v any) {
	for scope := e; scope != nil; scope = scope.parent {
		if scope.locals != nil {
			if _, ok := scope.locals[name]; ok {
				scope.locals[name] = v
				return
			}
		}
	}
	e.globals[name] = v
}

// evalLuaGlobals parses Lua source and evaluates the manifest subset: plain
// assignments, local variables, string/number/boolean literals, '..'
// concatenation, arithmetic on numbers and table constructors. Function
// definitions, calls and control flow are rejected, so a hostile manifest
// cannot run code or loop forever: the evaluator walks a finite tree.
func evalLuaGlobals(src []byte, name string) (*luaTable, any, error) {
	file, err := parser.Parse(src, name)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot parse %s: %v", name, err)
	}
	env := &luaEnv{globals: map[string]any{}}
	if err := evalBlock(env, &ast.Block{Stmts: file.Stmts}); err != nil {
		return nil, nil, err
	}
	table := newLuaTable()
	for k, v := range env.globals {
		table.set(k, v)
	}
	return table, env.returned, nil
}

func evalBlock(env *luaEnv, block *ast.Block) error {
	scope := &luaEnv{globals: env.globals, parent: env}
	for _, stmt := range block.Stmts {
		switch s := stmt.(type) {
		case *ast.LocalStmt:
			for i, name := range s.Names {
				var v any
				if i < len(s.Vals) {
					val, err := evalExpr(scope, s.Vals[i])
					if err != nil {
						return err
					}
					v = val
				}
				scope.define(name, v)
			}
		case *ast.AssignStmt:
			for i, target := range s.Targets {
				var v any
				if i < len(s.Vals) {
					val, err := evalExpr(scope, s.Vals[i])
					if err != nil {
						return err
					}
					v = val
				}
				if err := assignTo(scope, target, v); err != nil {
					return err
				}
			}
		case *ast.DoStmt:
			if err := evalBlock(scope, s.Body); err != nil {
				return err
			}
		case *ast.IfStmt:
			done := false
			for i, cond := range s.Conds {
				val, err := evalExpr(scope, cond)
				if err != nil {
					return err
				}
				if truthy(val) {
					if err := evalBlock(scope, s.Blocks[i]); err != nil {
						return err
					}
					done = true
					break
				}
			}
			if !done && s.Else != nil {
				if err := evalBlock(scope, s.Else); err != nil {
					return err
				}
			}
		case *ast.ReturnStmt:
			var vals []any
			for _, expr := range s.Vals {
				val, err := evalExpr(scope, expr)
				if err != nil {
					return err
				}
				vals = append(vals, val)
			}
			if len(vals) > 0 {
				scope.returned = vals[0]
			} else {
				scope.returned = nil
			}
			scope.sawReturn = true
			return nil
		case *ast.BreakStmt, *ast.LabelStmt, *ast.GotoStmt:
			return &evalError{line: stmtLine(stmt), what: "loop control"}
		default:
			return &evalError{line: stmtLine(stmt), what: "this statement"}
		}
	}
	// Propagate a chunk-level return up through the nested scopes.
	if scope.sawReturn {
		env.returned = scope.returned
		env.sawReturn = true
	}
	return nil
}

func assignTo(env *luaEnv, target ast.Expr, v any) error {
	switch t := target.(type) {
	case *ast.NameExpr:
		env.setGlobal(t.Name, v)
		return nil
	case *ast.IndexExpr:
		obj, err := evalExpr(env, t.Obj)
		if err != nil {
			return err
		}
		table, ok := obj.(*luaTable)
		if !ok {
			return &evalError{line: t.Line, what: "assignment into a non-table"}
		}
		key, err := evalExpr(env, t.Key)
		if err != nil {
			return err
		}
		table.set(key, v)
		return nil
	default:
		return &evalError{line: exprLine(target), what: "this assignment target"}
	}
}

func evalExpr(env *luaEnv, expr ast.Expr) (any, error) {
	switch e := expr.(type) {
	case *ast.NilExpr:
		return nil, nil
	case *ast.BoolExpr:
		return e.Val, nil
	case *ast.NumberExpr:
		return e.Val, nil
	case *ast.StringExpr:
		return e.Val, nil
	case *ast.ParenExpr:
		return evalExpr(env, e.X)
	case *ast.NameExpr:
		if v, ok := env.lookup(e.Name); ok {
			return v, nil
		}
		return nil, nil // an unset name is nil, like Lua
	case *ast.IndexExpr:
		obj, err := evalExpr(env, e.Obj)
		if err != nil {
			return nil, err
		}
		table, ok := obj.(*luaTable)
		if !ok {
			return nil, nil // indexing nil yields nil in Lua
		}
		key, err := evalExpr(env, e.Key)
		if err != nil {
			return nil, err
		}
		return table.get(key), nil
	case *ast.UnExpr:
		v, err := evalExpr(env, e.X)
		if err != nil {
			return nil, err
		}
		if e.Op == ast.UnNot {
			return !truthy(v), nil
		}
		if e.Op != ast.UnNeg {
			return nil, &evalError{line: e.Line, what: "this unary operator"}
		}
		n, ok := v.(float64)
		if !ok {
			return nil, &evalError{line: e.Line, what: "negation of a non-number"}
		}
		return -n, nil
	case *ast.BinExpr:
		return evalBin(env, e)
	case *ast.TableExpr:
		return evalTable(env, e)
	default:
		return nil, &evalError{line: exprLine(expr), what: "this expression"}
	}
}

func evalBin(env *luaEnv, e *ast.BinExpr) (any, error) {
	lv, err := evalExpr(env, e.L)
	if err != nil {
		return nil, err
	}
	rv, err := evalExpr(env, e.R)
	if err != nil {
		return nil, err
	}
	switch e.Op {
	case ast.OpConcat:
		ls, ok := toString(lv)
		if !ok {
			return nil, &evalError{line: e.Line, what: "concatenation of a non-string"}
		}
		rs, ok := toString(rv)
		if !ok {
			return nil, &evalError{line: e.Line, what: "concatenation of a non-string"}
		}
		return ls + rs, nil
	case ast.OpAdd, ast.OpSub, ast.OpMul, ast.OpDiv:
		ln, lok := lv.(float64)
		rn, rok := rv.(float64)
		if !lok || !rok {
			return nil, &evalError{line: e.Line, what: "arithmetic on a non-number"}
		}
		switch e.Op {
		case ast.OpAdd:
			return ln + rn, nil
		case ast.OpSub:
			return ln - rn, nil
		case ast.OpMul:
			return ln * rn, nil
		default:
			if rn == 0 {
				return nil, &evalError{line: e.Line, what: "division by zero"}
			}
			return ln / rn, nil
		}
	case ast.OpOr:
		if truthy(lv) {
			return lv, nil
		}
		return rv, nil
	case ast.OpAnd:
		if !truthy(lv) {
			return lv, nil
		}
		return rv, nil
	case ast.OpEQ, ast.OpNE, ast.OpLT, ast.OpGT, ast.OpLE, ast.OpGE:
		// Constant comparisons: the manifest subset stays side-effect free.
		if ln, lok := lv.(float64); lok {
			rn, rok := rv.(float64)
			if !rok {
				return nil, &evalError{line: e.Line, what: "comparing a number with a non-number"}
			}
			return compareOrder(ln, rn, e.Op), nil
		}
		ls, lok := lv.(string)
		rs, rok := rv.(string)
		if !lok || !rok {
			return nil, &evalError{line: e.Line, what: "this comparison"}
		}
		return compareOrder(ls, rs, e.Op), nil
	default:
		return nil, &evalError{line: e.Line, what: "this binary operator"}
	}
}

func compareOrder[T float64 | string](ln, rn T, op ast.BinOp) bool {
	switch op {
	case ast.OpEQ:
		return ln == rn
	case ast.OpNE:
		return ln != rn
	case ast.OpLT:
		return ln < rn
	case ast.OpGT:
		return ln > rn
	case ast.OpLE:
		return ln <= rn
	default:
		return ln >= rn
	}
}

func evalTable(env *luaEnv, e *ast.TableExpr) (any, error) {
	table := newLuaTable()
	arrayLen := 0
	for _, field := range e.Fields {
		val, err := evalExpr(env, field.Val)
		if err != nil {
			return nil, err
		}
		if field.Key == nil {
			arrayLen++
			table.set(float64(arrayLen), val)
			continue
		}
		key, err := evalExpr(env, field.Key)
		if err != nil {
			return nil, err
		}
		table.set(key, val)
	}
	return table, nil
}

func truthy(v any) bool {
	return v != nil && v != false
}

// toString renders a constant like Lua's tostring does (numbers via %g).
func toString(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64), true
	case bool:
		return strconv.FormatBool(t), true
	default:
		return "", false
	}
}

func stmtLine(stmt ast.Stmt) int {
	switch s := stmt.(type) {
	case *ast.LocalStmt:
		return s.Line
	case *ast.AssignStmt:
		return s.Line
	case *ast.DoStmt:
		return s.Line
	case *ast.IfStmt:
		return s.Line
	case *ast.ReturnStmt:
		return s.Line
	case *ast.BreakStmt:
		return s.Line
	case *ast.GotoStmt:
		return s.Line
	case *ast.LabelStmt:
		return s.Line
	}
	return 0
}

func exprLine(expr ast.Expr) int {
	switch e := expr.(type) {
	case *ast.NilExpr:
		return e.Line
	case *ast.BoolExpr:
		return e.Line
	case *ast.NumberExpr:
		return e.Line
	case *ast.StringExpr:
		return e.Line
	case *ast.NameExpr:
		return e.Line
	case *ast.IndexExpr:
		return e.Line
	case *ast.CallExpr:
		return e.Line
	case *ast.MethodExpr:
		return e.Line
	case *ast.FuncExpr:
		return e.Line
	case *ast.TableExpr:
		return e.Line
	case *ast.BinExpr:
		return e.Line
	case *ast.UnExpr:
		return e.Line
	case *ast.ParenExpr:
		return e.Line
	}
	return 0
}

// ---------------------------------------------------------------------------
// Rockspec
// ---------------------------------------------------------------------------

// SourceSpec is a rockspec's source table: where the package code comes from.
type SourceSpec struct {
	URL    string
	Dir    string // subdirectory inside the archive holding the sources
	Tag    string
	Branch string
}

// BuildSpec is a rockspec's build table.
type BuildSpec struct {
	Type       string
	LuaModules map[string]string // module name -> source file path
	Native     bool              // declares native (.c/.so) modules or a native backend
}

// SourceDep is a dependency fetched from a source rather than the install
// tree: dependencies = { strkit = { url = "github:you/strkit", tag = "v1" } }.
type SourceDep struct {
	Name   string // the dependency's package name (the table key)
	Req    Req    // name plus optional version constraint ("version" field)
	URL    string
	Tag    string
	Branch string
}

// Rockspec is the evaluated package manifest of one lug plugin version.
type Rockspec struct {
	Name       string
	Version    string
	Source     SourceSpec
	Deps       []Req       // interpreter constraints and already-installed packages
	SourceDeps []SourceDep // dependencies fetched from a source
	Build      BuildSpec
}

// ParseRockspec evaluates a rockspec file (a Lua file of plain assignments)
// and extracts the fields the installer needs.
func ParseRockspec(src []byte, name string) (*Rockspec, error) {
	table, _, err := evalLuaGlobals(src, name)
	if err != nil {
		return nil, err
	}
	spec := &Rockspec{}
	spec.Name = strings.ToLower(tableString(table, "package"))
	spec.Version = tableString(table, "version")
	if !validPackageName(spec.Name) {
		return nil, fmt.Errorf("%s: invalid package name %q", name, spec.Name)
	}
	if !validPackageVersion(spec.Version) {
		return nil, fmt.Errorf("%s: invalid package version %q", name, spec.Version)
	}

	if srcTable, ok := table.get("source").(*luaTable); ok {
		spec.Source.URL = tableString(srcTable, "url")
		spec.Source.Dir = tableString(srcTable, "dir")
		spec.Source.Tag = tableString(srcTable, "tag")
		spec.Source.Branch = tableString(srcTable, "branch")
		if spec.Source.Dir != "" && !validRelativePath(spec.Source.Dir) {
			return nil, fmt.Errorf("%s: source.dir %q is outside the package", name, spec.Source.Dir)
		}
	}

	deps, sourceDeps, err := tableDeps(table, "dependencies")
	if err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	spec.Deps = deps
	spec.SourceDeps = sourceDeps

	if buildTable, ok := table.get("build").(*luaTable); ok {
		spec.Build.Type = tableString(buildTable, "type")
		if mods, ok := buildTable.get("modules").(*luaTable); ok {
			// Old rockspec format: build.modules maps module names to files,
			// Lua and C alike. A table value is the modern C-module form
			// ({ sources = {...} }) — native by definition, never silently
			// skipped (a half-installed package is worse than a refusal).
			for _, k := range mods.keys {
				switch v := mods.vals[k].(type) {
				case string:
					if isNativePath(v) {
						spec.Build.Native = true
						continue
					}
					if spec.Build.LuaModules == nil {
						spec.Build.LuaModules = map[string]string{}
					}
					spec.Build.LuaModules[keyString(k)] = v
				case *luaTable:
					spec.Build.Native = true
				}
			}
		}
		if install, ok := buildTable.get("install").(*luaTable); ok {
			if lua, ok := install.get("lua").(*luaTable); ok {
				for _, k := range lua.keys {
					path, ok := lua.vals[k].(string)
					if !ok {
						continue
					}
					if spec.Build.LuaModules == nil {
						spec.Build.LuaModules = map[string]string{}
					}
					spec.Build.LuaModules[keyString(k)] = path
				}
			}
			if lib, ok := install.get("lib").(*luaTable); ok && len(lib.keys) > 0 {
				spec.Build.Native = true
			}
		}
	}
	switch spec.Build.Type {
	case "", "builtin", "module", "none":
	default:
		spec.Build.Native = true
	}
	return spec, nil
}

// tableDeps reads a dependency list: strings are requests ("lug >= 0.1",
// "penlight >= 1.0" for an already-installed package), tables are source
// dependencies ({ url = "...", tag = "..." } keyed by package name).
func tableDeps(table *luaTable, field string) ([]Req, []SourceDep, error) {
	v := table.get(field)
	depsTable, ok := v.(*luaTable)
	if !ok {
		return nil, nil, nil
	}
	var deps []Req
	var sourceDeps []SourceDep
	for _, k := range depsTable.keys {
		switch val := depsTable.vals[k].(type) {
		case string:
			req, err := ParseReq(val)
			if err != nil {
				return nil, nil, err
			}
			deps = append(deps, req)
		case *luaTable:
			dep := SourceDep{Name: keyString(k)}
			dep.URL = tableString(val, "url")
			dep.Tag = tableString(val, "tag")
			dep.Branch = tableString(val, "branch")
			if dep.URL == "" {
				return nil, nil, fmt.Errorf("source dependency %q declares no url", dep.Name)
			}
			if req, err := ParseReq(dep.Name); err != nil {
				return nil, nil, err
			} else {
				dep.Req = req
			}
			if version := tableString(val, "version"); version != "" {
				constrained, err := ParseReq(dep.Name + " " + version)
				if err != nil {
					return nil, nil, err
				}
				dep.Req = constrained
			}
			sourceDeps = append(sourceDeps, dep)
		}
	}
	slices.SortFunc(deps, func(a, b Req) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(sourceDeps, func(a, b SourceDep) int { return strings.Compare(a.Name, b.Name) })
	return deps, sourceDeps, nil
}

func tableString(table *luaTable, key string) string {
	if s, ok := table.get(key).(string); ok {
		return s
	}
	return ""
}

func keyString(k any) string {
	switch v := k.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	default:
		return fmt.Sprint(k)
	}
}

func validPackageName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\\`) {
		return false
	}
	for i, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') || (i == 0 && (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

func validPackageVersion(version string) bool {
	if version == "" || strings.TrimSpace(version) != version {
		return false
	}
	_, ok := ParseVersion(version)
	return ok
}

func validRelativePath(path string) bool {
	if path == "" || strings.ContainsAny(path, "\\\x00") || filepath.IsAbs(filepath.FromSlash(path)) {
		return false
	}
	clean := filepath.Clean(filepath.FromSlash(path))
	return clean != "." && clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

func isNativePath(path string) bool {
	return strings.HasSuffix(path, ".c") || strings.HasSuffix(path, ".cpp") ||
		strings.HasSuffix(path, ".cc") || strings.HasSuffix(path, ".h") ||
		strings.HasSuffix(path, ".hpp") || strings.HasSuffix(path, ".so") ||
		strings.HasSuffix(path, ".dll") || strings.HasSuffix(path, ".dylib")
}
