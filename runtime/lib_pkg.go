package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/pulseaiclub/lug/internal/pkgmgr"
)

// installPkg registers the "pkg" library: lug's package manager, which
// installs packages written for lug while a script runs — a plugin adds its
// dependency at the top and requires it right below:
//
//	pkg.add{ url = "github:you/my-plugin", tag = "v1.0.0" }
//	local plugin = require("my-plugin")
//
// Packages are installed from a git remote or an archive (a local path
// works the same way and is the usual dev loop), into a per-project tree
// (pkg.root, <cwd>/.lug by default), and are recorded in a lug.lock next to
// them. A lug package carries a rockspec (name, version, dependencies,
// build) and declares a "lug >= x.y" dependency; packages written against
// other Lua ecosystems are refused.
//
// Like http, this library can be taken out of an environment that must not
// touch the network or the disk:
//
//	env.Set("pkg", lug.Nil)
func installPkg(e *Env) {
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "pkg."+name)) }
	m := pkgmgr.NewManager(defaultPkgRoot())
	reg("add", func(e *Env, args []Value) []Value { return pkgAdd(e, m, args) })
	reg("remove", func(e *Env, args []Value) []Value { return pkgRemove(e, m, args) })
	reg("list", func(e *Env, args []Value) []Value { return pkgList(e, m, args) })
	reg("root", func(e *Env, args []Value) []Value { return pkgRoot(e, m, args) })
	reg("path", func(e *Env, args []Value) []Value { return pkgPath(e, m, args) })
	e.Set("pkg", TableVal(lib))
}

// defaultPkgRoot is the install tree when the script never called pkg.root:
// next to the current directory, so one project's packages stay its own.
func defaultPkgRoot() string {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	return filepath.Join(cwd, ".lug")
}

func pkgCtx(e *Env) (context.Context, context.CancelFunc) { return e.operationContext() }

// pkgAdd implements pkg.add: request strings and/or one options table.
func pkgAdd(e *Env, m *pkgmgr.Manager, args []Value) []Value {
	var opts pkgmgr.AddOptions
	var haveTable bool
	for _, arg := range args {
		switch {
		case arg.IsNil():
			continue
		case arg.Table() != nil:
			if haveTable {
				ErrorString("bad argument to 'pkg.add' (one options table at most)")
			}
			haveTable = true
			t := arg.Table()
			if req, ok := strOf(t.Get(String("req"))); ok && req != "" {
				opts.Reqs = append(opts.Reqs, req)
			}
			if url, ok := strOf(t.Get(String("url"))); ok && url != "" {
				opts.URL = url
			}
			if tag, ok := strOf(t.Get(String("tag"))); ok && tag != "" {
				opts.Tag = tag
			}
			if branch, ok := strOf(t.Get(String("branch"))); ok && branch != "" {
				opts.Branch = branch
			}
		default:
			req, ok := strOf(arg)
			if !ok {
				Errorf("bad argument to 'pkg.add' (string or table expected, got %s)", arg.Type())
			}
			opts.Reqs = append(opts.Reqs, req)
		}
	}
	if !haveTable && len(opts.Reqs) == 0 {
		ErrorString("bad argument #1 to 'pkg.add' (a request string like \"penlight >= 1.0\", or an options table, is required)")
	}
	ctx, cancel := pkgCtx(e)
	defer cancel()
	added, err := m.Add(ctx, opts)
	if err != nil {
		ErrorString(err.Error())
	}
	if err := refreshPkgPath(e, m); err != nil {
		ErrorString(err.Error())
	}
	result := NewTable()
	for _, entry := range added {
		result.Set(String(entry.Name), String(entry.Version))
	}
	return []Value{TableVal(result)}
}

// pkgRemove implements pkg.remove.
func pkgRemove(e *Env, m *pkgmgr.Manager, args []Value) []Value {
	name, ok := strOf(Arg(args, 0))
	if !ok || name == "" {
		Errorf("bad argument #1 to 'pkg.remove' (string expected, got %s)", Arg(args, 0).Type())
	}
	ctx, cancel := pkgCtx(e)
	defer cancel()
	removed, err := m.Remove(ctx, name)
	if err != nil {
		ErrorString(err.Error())
	}
	if err := refreshPkgPath(e, m); err != nil {
		ErrorString(err.Error())
	}
	result := NewTable()
	for i, name := range removed {
		result.Set(Int(int64(i+1)), String(name))
	}
	return []Value{TableVal(result)}
}

// pkgList implements pkg.list: a name -> version table of everything
// installed in the tree.
func pkgList(e *Env, m *pkgmgr.Manager, args []Value) []Value {
	list, err := m.List()
	if err != nil {
		ErrorString(err.Error())
	}
	result := NewTable()
	for _, entry := range list {
		result.Set(String(entry.Name), String(entry.Version))
	}
	return []Value{TableVal(result)}
}

// pkgRoot gets or sets the install tree root for this environment.
func pkgRoot(e *Env, m *pkgmgr.Manager, args []Value) []Value {
	if root, ok := strOf(Arg(args, 0)); ok && root != "" {
		m.Root = root
	}
	if err := refreshPkgPath(e, m); err != nil {
		ErrorString(err.Error())
	}
	return []Value{String(m.Root)}
}

// pkgPath rebuilds package.path from the install tree and returns it, for
// hosts that changed the tree outside pkg.add.
func pkgPath(e *Env, m *pkgmgr.Manager, args []Value) []Value {
	if err := refreshPkgPath(e, m); err != nil {
		ErrorString(err.Error())
	}
	pkg := e.Get("package")
	if t := pkg.Table(); t != nil {
		return []Value{t.Get(String("path"))}
	}
	return []Value{Nil}
}

// refreshPkgPath rewrites package.path after a tree change: the installed
// packages' src dirs first, then whatever the script or host had configured.
func refreshPkgPath(e *Env, m *pkgmgr.Manager) error {
	pkg := e.Get("package")
	t := pkg.Table()
	if t == nil {
		return nil // no package library in this environment
	}
	patterns, err := m.PathPatterns()
	if err != nil {
		return err
	}
	current, _ := strOf(t.Get(String("path")))
	var kept []string
	for _, entry := range strings.Split(current, ";") {
		if entry == "" {
			continue
		}
		// Drop entries this tree (or any default-named .lug tree) installed;
		// keep the rest.
		if isManagedPath(entry, m.Root) {
			continue
		}
		kept = append(kept, entry)
	}
	parts := append([]string{}, patterns...)
	parts = append(parts, kept...)
	t.Set(String("path"), String(strings.Join(parts, ";")))
	return nil
}

// isManagedPath reports whether a package.path entry was installed by a lug
// package tree: the current one, or one named .lug (the default root). The
// root must match on a directory boundary, so /tree does not swallow
// entries from /tree-other.
func isManagedPath(entry, root string) bool {
	if entry == "" {
		return false
	}
	if root != "" && strings.Contains(entry, root+"/") {
		return true
	}
	return strings.Contains(entry, "/.lug/")
}
