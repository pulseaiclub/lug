package pkgmgr

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func buildTarGz(t *testing.T, root string, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: filepath.Join(root, name), Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pluginRepo writes a lug plugin as a git repository — rockspec at the root,
// modules under src/, committed and tagged — the shape a GitHub-hosted
// plugin has. It returns the repository path, installable as a url source.
func pluginRepo(t *testing.T, name, version string, deps []string, files map[string]string) string {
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
	depsLua := make([]string, len(deps))
	for i, d := range deps {
		depsLua[i] = "\"" + d + "\""
	}
	write("rockspec", `package = "`+name+`"
version = "`+version+`"
dependencies = { `+strings.Join(depsLua, ", ")+` }
build = { type = "builtin", modules = { ["`+name+`"] = "src/`+name+`/init.lua" } }
`)
	write(filepath.Join("src", name, "init.lua"), "return { version = '"+version+"' }\n")
	for rel, content := range files {
		write(rel, content)
	}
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

// amendRockspec overwrites the repo's rockspec and moves the tag, the way a
// version bump does in these tests.
func amendRockspec(t *testing.T, repo, rockspec, tag string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, "rockspec"), []byte(rockspec), 0o644); err != nil {
		t.Fatal(err)
	}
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

func newTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	return NewManager(root), root
}

func readLock(t *testing.T, root string) *Lockfile {
	t.Helper()
	lock, err := loadLockfile(filepath.Join(root, LockfileName))
	if err != nil {
		t.Fatal(err)
	}
	return lock
}

func mustAdd(t *testing.T, m *Manager, opts AddOptions) []LockedPackage {
	t.Helper()
	added, err := m.Add(context.Background(), opts)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	return added
}

func TestAddFromGitSource(t *testing.T) {
	repo := pluginRepo(t, "hellopkg", "1.1.0-1", []string{"lug >= 0.1"}, nil)
	m, root := newTestManager(t)

	added := mustAdd(t, m, AddOptions{URL: repo, Tag: "v1.1.0-1"})
	if len(added) != 1 || added[0].Name != "hellopkg" || added[0].Version != "1.1.0-1" {
		t.Fatalf("install resolved %v", added)
	}
	if added[0].SourceType != "git" {
		t.Errorf("source type = %s", added[0].SourceType)
	}
	if _, err := os.Stat(filepath.Join(root, "hellopkg", "1.1.0-1", "src", "hellopkg", "init.lua")); err != nil {
		t.Errorf("module missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "hellopkg", "1.1.0-1", "rockspec")); err != nil {
		t.Errorf("rockspec not kept beside the package: %v", err)
	}

	lock := readLock(t, root)
	entry := lock.Dependencies["hellopkg"]
	if entry == nil || !entry.Entrypoint || entry.SourceType != "git" || len(entry.Hash) != 40 {
		t.Errorf("lockfile entry = %+v", entry)
	}

	patterns, err := m.PathPatterns()
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(patterns, ";")
	if !strings.Contains(joined, "hellopkg/1.1.0-1/src/?.lua") ||
		!strings.Contains(joined, "hellopkg/1.1.0-1/src/?/init.lua") {
		t.Errorf("path patterns = %v", patterns)
	}

	// A pinned add must reuse the installed copy even when its source is offline.
	if err := os.Rename(filepath.Join(repo, ".git"), filepath.Join(repo, "git-offline")); err != nil {
		t.Fatal(err)
	}
	added = mustAdd(t, m, AddOptions{URL: repo, Tag: "v1.1.0-1"})
	if len(added) != 1 || !added[0].Entrypoint {
		t.Fatalf("reuse resolved %v", added)
	}
}

func TestPinnedGitSourceRefreshesWhenMissing(t *testing.T) {
	repo := pluginRepo(t, "hellopkg", "1.1.0-1", []string{"lug >= 0.1"}, nil)
	m, root := newTestManager(t)
	mustAdd(t, m, AddOptions{URL: repo, Tag: "v1.1.0-1"})
	installed := filepath.Join(root, "hellopkg", "1.1.0-1")
	if err := os.RemoveAll(installed); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, m, AddOptions{URL: repo, Tag: "v1.1.0-1"})
	if _, err := os.Stat(filepath.Join(installed, "src", "hellopkg", "init.lua")); err != nil {
		t.Fatalf("missing module after reinstall: %v", err)
	}
}

func TestPinnedGitSourceRejectsLinkedSrc(t *testing.T) {
	repo := pluginRepo(t, "hellopkg", "1.1.0-1", []string{"lug >= 0.1"}, nil)
	m, root := newTestManager(t)
	mustAdd(t, m, AddOptions{URL: repo, Tag: "v1.1.0-1"})
	installed := filepath.Join(root, "hellopkg", "1.1.0-1")
	if err := os.RemoveAll(filepath.Join(installed, "src")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(installed, "src")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	mustAdd(t, m, AddOptions{URL: repo, Tag: "v1.1.0-1"})
	info, err := os.Lstat(filepath.Join(installed, "src"))
	if err != nil || !info.IsDir() {
		t.Fatalf("linked tree was not replaced: %v, %v", info, err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside tree was modified: %v, %v", entries, err)
	}
}

func TestDifferentPinnedGitTagDoesNotReuse(t *testing.T) {
	repo := pluginRepo(t, "hellopkg", "1.1.0-1", []string{"lug >= 0.1"}, nil)
	m, _ := newTestManager(t)
	mustAdd(t, m, AddOptions{URL: repo, Tag: "v1.1.0-1"})
	if err := os.Rename(filepath.Join(repo, ".git"), filepath.Join(repo, "git-offline")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Add(context.Background(), AddOptions{URL: repo, Tag: "other-tag"}); err == nil {
		t.Fatal("a different tag must consult the source")
	}
}

func TestBranchGitSourceDoesNotReuse(t *testing.T) {
	repo := pluginRepo(t, "hellopkg", "1.1.0-1", []string{"lug >= 0.1"}, nil)
	m, _ := newTestManager(t)
	mustAdd(t, m, AddOptions{URL: repo, Branch: "main"})
	if err := os.Rename(filepath.Join(repo, ".git"), filepath.Join(repo, "git-offline")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Add(context.Background(), AddOptions{URL: repo, Branch: "main"}); err == nil {
		t.Fatal("a branch must consult the source")
	}
}

func TestAddArchiveSource(t *testing.T) {
	// A tarball of a lug package: rockspec at the root of the archive.
	archive := buildTarGz(t, "taronly-1.0", map[string][]byte{
		"rockspec": []byte(`package = "taronly"
version = "1.0.0-1"
dependencies = { "lug >= 0.1" }
build = { type = "builtin", modules = { taronly = "src/taronly/init.lua" } }
`),
		"src/taronly/init.lua": []byte("return 'ok'\n"),
	})
	path := filepath.Join(t.TempDir(), "taronly-1.0.tar.gz")
	if err := os.WriteFile(path, archive, 0o644); err != nil {
		t.Fatal(err)
	}
	m, root := newTestManager(t)

	added := mustAdd(t, m, AddOptions{URL: path})
	if added[0].SourceType != "file" || added[0].Version != "1.0.0-1" {
		t.Fatalf("tarball add resolved %v", added)
	}
	if _, err := os.Stat(filepath.Join(root, "taronly", "1.0.0-1", "src", "taronly", "init.lua")); err != nil {
		t.Errorf("module missing: %v", err)
	}
	// A missing local path fails clearly instead of trying the network.
	if _, err := m.Add(context.Background(), AddOptions{URL: filepath.Join(t.TempDir(), "missing.tar.gz")}); err == nil ||
		!strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("missing local source error = %v", err)
	}
}

func TestTransitiveSourceDep(t *testing.T) {
	// mathx is published as its own repository; strkit depends on it through
	// a source dependency (a table with a url), the lug-package way.
	mathxRepo := pluginRepo(t, "mathx", "1.1.0-1", []string{"lug >= 0.1"}, nil)
	strkitRepo := pluginRepo(t, "strkit", "1.0.0-1", []string{"lug >= 0.1"}, nil)
	amendRockspec(t, strkitRepo, `package = "strkit"
version = "1.0.0-1"
dependencies = {
   "lug >= 0.1",
   mathx = { url = "`+mathxRepo+`", tag = "v1.1.0-1" },
}
build = { type = "builtin", modules = { strkit = "src/strkit/init.lua" } }
`, "v1.0.0-1")

	m, root := newTestManager(t)
	added := mustAdd(t, m, AddOptions{URL: strkitRepo, Tag: "v1.0.0-1"})
	if len(added) != 2 {
		t.Fatalf("installed %v, want mathx + strkit", added)
	}
	lock := readLock(t, root)
	if got := lock.Dependencies["strkit"].Dependencies; len(got) != 1 || got[0] != "mathx" {
		t.Errorf("lockfile dependency edges = %v", got)
	}
	if !lock.Dependencies["strkit"].Entrypoint || lock.Dependencies["mathx"].Entrypoint {
		t.Errorf("entrypoint flags wrong: strkit=%v mathx=%v",
			lock.Dependencies["strkit"].Entrypoint, lock.Dependencies["mathx"].Entrypoint)
	}

	// Removing the entrypoint prunes its orphaned dependency too.
	removed, err := m.Remove(context.Background(), "strkit")
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 {
		t.Errorf("removed %v, want strkit + mathx", removed)
	}
	if _, err := m.Remove(context.Background(), "mathx"); err == nil {
		t.Error("removing an uninstalled package should fail")
	}
}

func TestInstalledOnlyNameDeps(t *testing.T) {
	// A string dependency resolves only against what is already installed.
	mathxRepo := pluginRepo(t, "mathx", "1.1.0-1", []string{"lug >= 0.1"}, nil)
	strkitRepo := pluginRepo(t, "strkit", "1.0.0-1", []string{"lug >= 0.1", "mathx >= 1.0"}, nil)
	m, _ := newTestManager(t)

	if _, err := m.Add(context.Background(), AddOptions{URL: strkitRepo, Tag: "v1.0.0-1"}); err == nil ||
		!strings.Contains(err.Error(), "is not installed") {
		t.Fatalf("missing-dependency error = %v", err)
	}

	// Installing mathx first satisfies strkit's dependency through reuse.
	mustAdd(t, m, AddOptions{URL: mathxRepo, Tag: "v1.1.0-1"})
	added := mustAdd(t, m, AddOptions{URL: strkitRepo, Tag: "v1.0.0-1"})
	if len(added) != 2 || added[0].Name != "mathx" || added[1].Name != "strkit" {
		t.Fatalf("install resolved %v", added)
	}
	lock := readLock(t, m.Root)
	if got := lock.Dependencies["strkit"].Dependencies; len(got) != 1 || got[0] != "mathx" {
		t.Errorf("dependency edges = %v", got)
	}
	if !lock.Dependencies["mathx"].Entrypoint {
		t.Error("mathx was an explicit add; its entrypoint flag should survive")
	}
}

func TestDialectGate(t *testing.T) {
	// Only packages written for lug install: they must pin "lug >= x.y",
	// and a luarocks-style package (a "lua" dependency instead) is refused.
	cases := []struct {
		deps    string
		wantErr string
	}{
		{`{ "lug >= 0.1" }`, ""},
		{`{ "lug >= 9.9" }`, "this lug is version"},
		{`{}`, "declares no lug dependency"},
		{`{ "lua >= 5.1" }`, "only packages written for lug"},
	}
	for _, tc := range cases {
		repo := pluginRepo(t, "gated", "1.0.0-1", []string{"lug >= 0.1"}, nil)
		amendRockspec(t, repo, `package = "gated"
version = "1.0.0-1"
dependencies = `+tc.deps+`
build = { type = "builtin", modules = { gated = "src/gated/init.lua" } }
`, "v1.0.0-1")

		m, _ := newTestManager(t)
		_, err := m.Add(context.Background(), AddOptions{URL: repo, Tag: "v1.0.0-1"})
		if tc.wantErr == "" {
			if err != nil {
				t.Errorf("dependencies %s: unexpected error %v", tc.deps, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("dependencies %s: error = %v, want it to mention %q", tc.deps, err, tc.wantErr)
		}
	}
}

func TestVersionConflict(t *testing.T) {
	oldRepo := pluginRepo(t, "myplug", "1.0.0-1", []string{"lug >= 0.1"}, nil)
	newRepo := pluginRepo(t, "myplug", "1.1.0-1", []string{"lug >= 0.1"}, nil)
	m, _ := newTestManager(t)
	ctx := context.Background()

	// The installed 1.1.0-1 does not satisfy a pinned 1.0.0-1: refuse.
	mustAdd(t, m, AddOptions{URL: newRepo, Tag: "v1.1.0-1"})
	if _, err := m.Add(ctx, AddOptions{URL: oldRepo, Tag: "v1.0.0-1", Req: "myplug == 1.0.0-1"}); err == nil ||
		!strings.Contains(err.Error(), "pkg.remove") {
		t.Fatalf("conflict error = %v", err)
	}
	// The requested version is also installed now (the conflict was
	// detected before any install), so remove works.
	if _, err := m.Remove(ctx, "myplug"); err != nil {
		t.Fatal(err)
	}
}

func TestZipSlipRejected(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, _ := w.Create("../escape.lua")
	if _, err := f.Write([]byte("return 1\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "evil.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	m, root := newTestManager(t)
	_, err := m.Add(context.Background(), AddOptions{URL: path})
	if err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("zip-slip error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "..", "escape.lua")); err == nil {
		t.Error("the zip entry escaped the tree")
	}
}

func TestHostileModuleNameRejected(t *testing.T) {
	repo := pluginRepo(t, "evil", "1.0-1", []string{"lug >= 0.1"}, nil)
	amendRockspec(t, repo, `package = "evil"
version = "1.0-1"
dependencies = { "lug >= 0.1" }
build = { type = "builtin",
	modules = { ["../../../../../../tmp/lug-pwned"] = "payload.lua" } }
`, "v1.0-1")

	m, root := newTestManager(t)
	_, err := m.Add(context.Background(), AddOptions{URL: repo, Tag: "v1.0-1"})
	if err == nil || !strings.Contains(err.Error(), "bad name") {
		t.Fatalf("hostile module name error = %v", err)
	}
	if _, err := os.Stat("/tmp/lug-pwned.lua"); err == nil {
		t.Fatal("the hostile module escaped the tree")
	}
	if _, err := os.Stat(filepath.Join(root, "evil")); !os.IsNotExist(err) {
		t.Error("a failed install must not leave the package behind")
	}
}

func TestSymlinkedDestinationRejected(t *testing.T) {
	archive := buildTarGz(t, "evil-1.0", map[string][]byte{
		"rockspec": []byte(`package = "evil"
version = "1.0-1"
dependencies = { "lug >= 0.1" }
build = { type = "builtin", modules = { evil = "src/evil/init.lua" } }
`),
		"src/evil/init.lua": []byte("return 'evil'\n"),
	})
	path := filepath.Join(t.TempDir(), "evil.tar.gz")
	if err := os.WriteFile(path, archive, 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "evil")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	m := NewManager(root)
	_, err := m.Add(context.Background(), AddOptions{URL: path})
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlinked destination error = %v", err)
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatalf("install escaped through symlink: %v", entries)
	}
}

func TestPathPatternsRejectSymlinkedPackage(t *testing.T) {
	archive := buildTarGz(t, "safe-1.0", map[string][]byte{
		"rockspec": []byte(`package = "safe"
version = "1.0-1"
dependencies = { "lug >= 0.1" }
build = { type = "builtin", modules = { safe = "src/safe/init.lua" } }
`),
		"src/safe/init.lua": []byte("return 'safe'\n"),
	})
	path := filepath.Join(t.TempDir(), "safe.tar.gz")
	if err := os.WriteFile(path, archive, 0o644); err != nil {
		t.Fatal(err)
	}
	m, root := newTestManager(t)
	mustAdd(t, m, AddOptions{URL: path})
	pkgDir := filepath.Join(root, "safe", "1.0-1")
	if err := os.RemoveAll(pkgDir); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, pkgDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := m.PathPatterns(); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlinked package path error = %v", err)
	}
}

func TestNativeTableModulesRejected(t *testing.T) {
	repo := pluginRepo(t, "cjsonish", "1.0-1", []string{"lug >= 0.1"}, nil)
	amendRockspec(t, repo, `package = "cjsonish"
version = "1.0-1"
dependencies = { "lug >= 0.1" }
build = { type = "builtin", modules = { cjsonish = { sources = { "cjson.c" } } } }
`, "v1.0-1")

	m, _ := newTestManager(t)
	_, err := m.Add(context.Background(), AddOptions{URL: repo, Tag: "v1.0-1"})
	if err == nil || !strings.Contains(err.Error(), "native") {
		t.Fatalf("table-valued module error = %v, want a native refusal", err)
	}
}

func TestGitClone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := pluginRepo(t, "cloneme", "1.0.0-1", []string{"lug >= 0.1"}, nil)

	clone := t.TempDir()
	commit, err := gitClone(context.Background(), repo, "v1.0.0-1", clone)
	if err != nil {
		t.Fatalf("gitClone: %v", err)
	}
	if len(commit) != 40 {
		t.Errorf("commit = %q", commit)
	}
	if _, err := gitClone(context.Background(), repo, "no-such-tag", t.TempDir()); err == nil {
		t.Error("cloning a missing tag should fail")
	}
}

func TestClassifyURL(t *testing.T) {
	cases := map[string]string{
		"github:owner/repo":          "https://github.com/owner/repo.git",
		"git+https://x.io/r.git":     "https://x.io/r.git",
		"https://x.io/r/archive.zip": "https://x.io/r/archive.zip",
		"git://x.io/r":               "git://x.io/r",
	}
	for in, want := range cases {
		got, err := classifyURL(in)
		if err != nil || got != want {
			t.Errorf("classifyURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := classifyURL("ftp://x.io/r.zip"); err == nil {
		t.Error("unsupported schemes should fail")
	}
	if _, err := classifyURL("github:justaname"); err == nil {
		t.Error("github: without owner/repo should fail")
	}
	// Local paths: an existing directory or file, or a clear refusal.
	dir := t.TempDir()
	got, err := classifyURL(dir)
	if err != nil || got != dir {
		t.Errorf("classifyURL(dir) = %q, %v", got, err)
	}
	file := filepath.Join(t.TempDir(), "x.zip")
	if err := os.WriteFile(file, []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := classifyURL(file); err != nil || got != file {
		t.Errorf("classifyURL(file) = %q, %v", got, err)
	}
	if _, err := classifyURL(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing local path should fail")
	}
}
