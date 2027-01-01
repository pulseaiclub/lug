package lug_test

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pulseaiclub/lug"
	"github.com/pulseaiclub/lug/runtime"
)

// makePluginRepo writes a lug plugin as a git repository (rockspec at the
// root, modules under src/, tagged) — the shape GitHub-hosted plugins have.
// It returns the repository path, usable as a pkg.add url.
func makePluginRepo(t *testing.T, name, version string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := t.TempDir()
	write := func(rel, content string) {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("rockspec", fmt.Sprintf(`package = "%s"
version = "%s"
dependencies = { "lug >= 0.1" }
build = { type = "builtin", modules = { ["%s"] = "src/%s/init.lua" } }
`, name, version, name, name))
	write(filepath.Join("src", name, "init.lua"), fmt.Sprintf(`return { greet = function() return "hi from %s" end }`, version))
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("add", ".")
	run("commit", "-q", "-m", version)
	run("tag", "v"+version)
	return repo
}

func pluginEnv(t *testing.T) (*lug.Env, string) {
	t.Helper()
	root := t.TempDir()
	env := lug.New()
	mustDo(t, env, fmt.Sprintf(`pkg.root(%q)`, root))
	return env, root
}

func mustDo(t *testing.T, env *lug.Env, script string) []lug.Value {
	t.Helper()
	rets, err := lug.DoString(env, script)
	if err != nil {
		t.Fatalf("script %q: %v", script, err)
	}
	return rets
}

func TestPkgAddAndRequire(t *testing.T) {
	repo := makePluginRepo(t, "hellopkg", "1.1.0-1")
	env, root := pluginEnv(t)
	mustDo(t, env, fmt.Sprintf(`pkg.add{ url = %q, tag = "v1.1.0-1" }`, repo))

	// The module is requireable immediately after the install.
	rets := mustDo(t, env, `local m = require("hellopkg"); return m.greet()`)
	if got, ok := lug.GetOK[string](rets, 0); !ok || got != "hi from 1.1.0-1" {
		t.Fatalf("required module greeted %q, %v", got, ok)
	}

	// The version was recorded.
	list := mustDo(t, env, `return pkg.list()`)
	tbl := list[0].Table()
	if tbl == nil || tbl.Get(lug.String("hellopkg")).Str() != "1.1.0-1" {
		t.Fatalf("pkg.list = %v", list[0])
	}

	// The tree's src dir joined package.path.
	if path := mustDo(t, env, `return package.path`)[0].Str(); !strings.Contains(path, root) {
		t.Errorf("package.path = %q, want it to include the tree %q", path, root)
	}

	// A second add of the same source is a no-op reuse.
	mustDo(t, env, fmt.Sprintf(`pkg.add{ url = %q, tag = "v1.1.0-1" }`, repo))
	tbl = mustDo(t, env, `return pkg.list()`)[0].Table()
	if tbl == nil || tbl.Get(lug.String("hellopkg")).Str() != "1.1.0-1" {
		t.Fatalf("pkg.list after reuse = %v", tbl)
	}
}

func TestPkgAddPinnedVersion(t *testing.T) {
	repo := makePluginRepo(t, "hellopkg", "1.0.0-1")
	env, _ := pluginEnv(t)
	mustDo(t, env, fmt.Sprintf(`pkg.add{ url = %q, tag = "v1.0.0-1", req = "hellopkg == 1.0.0-1" }`, repo))
	rets := mustDo(t, env, `local m = require("hellopkg"); return m.greet()`)
	if got, _ := lug.GetOK[string](rets, 0); got != "hi from 1.0.0-1" {
		t.Fatalf("pinned version greeted %q", got)
	}
}

func TestPkgAddRefusals(t *testing.T) {
	repo := makePluginRepo(t, "hellopkg", "1.0.0-1")
	env, _ := pluginEnv(t)

	// A bare name without a source cannot resolve.
	if _, err := lug.DoString(env, `pkg.add("hellopkg")`); err == nil {
		t.Fatal("a name without a source should not install")
	}

	// The tag must exist in the remote.
	if _, err := lug.DoString(env, fmt.Sprintf(`pkg.add{ url = %q, tag = "v9.9.9" }`, repo)); err == nil {
		t.Fatal("installing a missing tag should fail")
	}

	// A source without a rockspec is not a lug package.
	bare := filepath.Join(t.TempDir(), "bare.zip")
	writeTestZip(t, bare, map[string]string{"anything.lua": "return 1\n"})
	if _, err := lug.DoString(env, fmt.Sprintf(`pkg.add{ url = %q }`, bare)); err == nil {
		t.Fatal("an archive without a rockspec should be refused")
	}

	// A luarocks-style package (a lua dependency, no lug dependency) is not
	// installable: lug packages pin the interpreter with lug >= x.y.
	rocksRepo := makePluginRepo(t, "rocksstyle", "1.0-1")
	if err := os.WriteFile(filepath.Join(rocksRepo, "rockspec"), []byte(`package = "rocksstyle"
version = "1.0-1"
dependencies = { "lua >= 5.1" }
build = { type = "builtin", modules = { rocksstyle = "src/rocksstyle.lua" } }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	retag(t, rocksRepo, "v1.0-1")
	if _, err := lug.DoString(env, fmt.Sprintf(`pkg.add{ url = %q, tag = "v1.0-1" }`, rocksRepo)); err == nil {
		t.Fatal("a package without a lug dependency should be refused")
	} else if !strings.Contains(err.Error(), "only packages written for lug") {
		t.Fatalf("unexpected refusal: %v", err)
	}
}

// retag amends the repo's commit and moves the tag, the way a version bump
// does in these tests.
func retag(t *testing.T, repo, tag string) {
	t.Helper()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("add", ".")
	run("commit", "-q", "--amend", "-m", tag)
	run("tag", "-f", tag)
}

func TestPkgRemove(t *testing.T) {
	repo := makePluginRepo(t, "hellopkg", "1.0.0-1")
	env, _ := pluginEnv(t)
	mustDo(t, env, fmt.Sprintf(`pkg.add{ url = %q, tag = "v1.0.0-1" }`, repo))

	mustDo(t, env, `pkg.remove("hellopkg")`)
	if tbl := mustDo(t, env, `return pkg.list()`)[0].Table(); tbl != nil && tbl.Len() != 0 {
		t.Fatalf("pkg.list after remove = %v", tbl)
	}
	// require no longer resolves it.
	if _, err := lug.DoString(env, `require("hellopkg")`); err == nil {
		t.Fatal("require should fail after removal")
	}
	// Removing something not installed fails.
	if _, err := lug.DoString(env, `pkg.remove("hellopkg")`); err == nil {
		t.Fatal("removing an uninstalled package should fail")
	}
}

func TestPkgRootDefault(t *testing.T) {
	env := lug.New()
	if root := lug.Get[string](mustDo(t, env, `return pkg.root()`), 0); root == "" {
		t.Fatal("pkg.root() returned an empty default")
	}
}

func TestPackageSearchersTable(t *testing.T) {
	env := lug.New()
	// package.searchers exists, has the preload and file searchers, and a
	// host or library can append its own.
	mustDo(t, env, `
		assert(type(package.searchers) == "table", "package.searchers missing")
		assert(type(package.searchers[1]) == "function", "preload searcher missing")
		assert(type(package.searchers[2]) == "function", "file searcher missing")
		package.searchers[3] = function(name)
			if name == "via.searcher" then return function() return "found" end end
			return nil
		end
	`)
	rets := mustDo(t, env, `return require("via.searcher")`)
	if got, _ := lug.GetOK[string](rets, 0); got != "found" {
		t.Fatalf("custom searcher result = %v", got)
	}
	// package.config mirrors Lua 5.4's shape (directory separator first).
	if got := lug.Get[string](mustDo(t, env, `return package.config:sub(1, 1)`), 0); got != "/" {
		t.Fatalf("package.config dir separator = %q", got)
	}
}

// Rewriting package.preload to nil (or a non-table) must not turn require
// into a Go panic: it degrades to a plain module-not-found error.
func TestRequireWithBrokenPreload(t *testing.T) {
	env := lug.New()
	mustDo(t, env, `package.preload = nil`)
	if _, err := lug.DoString(env, `require("anything")`); err == nil {
		t.Fatal("require after preload=nil should fail with a Lua error")
	} else if strings.Contains(err.Error(), "runtime error") {
		t.Fatalf("require after preload=nil panicked instead of erroring: %v", err)
	}
	mustDo(t, env, `package.preload = "nope"`)
	if _, err := lug.DoString(env, `require("anything")`); err == nil {
		t.Fatal("require after preload=string should fail with a Lua error")
	} else if strings.Contains(err.Error(), "runtime error") {
		t.Fatalf("require after preload=string panicked instead of erroring: %v", err)
	}
	// Preload still works when it is a table again.
	mustDo(t, env, `package.preload = { ok = function() return "yes" end }`)
	if got := lug.Get[string](mustDo(t, env, `return require("ok")`), 0); got != "yes" {
		t.Fatalf("preload after restore returned %q", got)
	}
}

// The pkg library is removable, like http: hosts that must not let scripts
// install packages drop the global.
func TestPkgLibraryOptOut(t *testing.T) {
	env := lug.NewWithOptions(lug.EnvOptions{
		Libraries: append(lug.DefaultLibraries(), func(e *runtime.Env) { e.Set("pkg", lug.Nil) }),
	})
	rets := mustDo(t, env, `return pkg`)
	if !rets[0].IsNil() {
		t.Fatal("pkg should be absent after the host removed it")
	}
}

// writeTestZip writes a zip archive to path.
func writeTestZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
