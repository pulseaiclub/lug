package pkgmgr

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// installNode downloads, unpacks and builds one resolved package into the
// tree: <root>/<name>/<version>/src holds the Lua modules, and the package's
// rockspec is kept alongside for reference. It returns the integrity hash to
// record in the lockfile.
func (m *Manager) installNode(ctx context.Context, node *resolved) (string, error) {
	if node.version.Raw == "" {
		return "", fmt.Errorf("package %s has no resolvable version; refusing to install it unversioned", node.name)
	}
	dir, err := validatePackagePath(m.Root, node.name, node.version.Raw)
	if err != nil {
		return "", err
	}
	// The sources land in work/unpacked; the finished package assembles in
	// work/dest and is swapped into place. A failure anywhere above leaves
	// the installed tree untouched, and nothing of the source tree bleeds
	// into the layout picking below.
	if err := os.MkdirAll(m.Root, 0o755); err != nil {
		return "", err
	}
	work, err := os.MkdirTemp(m.Root, "."+node.name+"-"+node.version.Raw+".incoming-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(work) }()
	unpacked := filepath.Join(work, "unpacked")
	if err := os.MkdirAll(unpacked, 0o755); err != nil {
		return "", err
	}

	hash := ""
	var spec *Rockspec
	switch node.sourceType {
	case "url", "file":
		var data []byte
		var err error
		if node.sourceType == "file" {
			data, err = os.ReadFile(node.source)
			if err != nil {
				return "", err
			}
		} else {
			data, err = getURL(ctx, m.client(), m.cacheDir(), node.source)
			if err != nil {
				return "", err
			}
		}
		hash = sha256Prefix(data)
		if err := unpackArchive(data, unpacked); err != nil {
			return "", err
		}
		if rockspecPath := findRockspec(unpacked); rockspecPath != "" {
			data, err := os.ReadFile(rockspecPath)
			if err != nil {
				return "", err
			}
			spec, err = ParseRockspec(data, filepath.Base(rockspecPath))
			if err != nil {
				return "", err
			}
		}
	case "git":
		commit, err := gitClone(ctx, node.source, node.ref, unpacked)
		if err != nil {
			return "", err
		}
		hash = commit
		if rockspecPath := findRockspec(unpacked); rockspecPath != "" {
			data, err := os.ReadFile(rockspecPath)
			if err != nil {
				return "", err
			}
			spec, err = ParseRockspec(data, filepath.Base(rockspecPath))
			if err != nil {
				return "", err
			}
		}
	default:
		return "", fmt.Errorf("unknown source type %q", node.sourceType)
	}
	if spec == nil {
		return "", fmt.Errorf("no rockspec found in the source: only lug packages (a rockspec plus src/ modules) can be installed")
	}
	if spec.Name != "" && spec.Name != node.name {
		return "", fmt.Errorf("the source of %s declares package %q", node.name, spec.Name)
	}
	if spec.Version != "" && node.version.Raw != "" && !sameVersion(spec.Version, node.version.Raw) {
		return "", fmt.Errorf("the source of %s %s declares version %s", node.name, node.version.Raw, spec.Version)
	}

	// The rockspec's source.dir narrows the source tree when it names an
	// existing subdirectory.
	tree := unpacked
	if spec.Source.Dir != "" {
		sub := filepath.Join(tree, filepath.FromSlash(spec.Source.Dir))
		if !contains(tree, sub) || !dirExists(sub) {
			return "", fmt.Errorf("source.dir %q is outside or missing from the unpacked source", spec.Source.Dir)
		}
		if err := rejectSymlinkPath(tree, sub); err != nil {
			return "", fmt.Errorf("source.dir %q uses a symlink: %v", spec.Source.Dir, err)
		}
		tree = sub
	}
	if spec.Build.Native {
		return "", fmt.Errorf("package %s needs native compilation (C code or the %q build backend), which lug cannot run; it needs a real Lua with C modules",
			node.name, spec.Build.Type)
	}

	// Assemble the finished package inside the work dir, then swap it into
	// place: a failure anywhere above leaves the installed tree untouched.
	dest := filepath.Join(work, "dest")
	src := filepath.Join(dest, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		return "", err
	}
	if err := installModules(tree, src, node.name, spec.Build.LuaModules); err != nil {
		return "", err
	}
	// Keep the rockspec beside the package: it documents what was installed.
	// A packed rock keeps it in the packing wrapper, next to the sources.
	rockspecPath := findRockspec(tree)
	if rockspecPath == "" {
		rockspecPath = findRockspec(work)
	}
	if rockspecPath != "" {
		if data, err := os.ReadFile(rockspecPath); err == nil {
			if err := os.WriteFile(filepath.Join(dest, "rockspec"), data, 0o644); err != nil {
				return "", fmt.Errorf("cannot write the rockspec: %v", err)
			}
		}
	}
	if _, err := validatePackagePath(m.Root, node.name, node.version.Raw); err != nil {
		return "", err
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	if _, err := validatePackagePath(m.Root, node.name, node.version.Raw); err != nil {
		return "", err
	}
	if err := os.Rename(dest, dir); err != nil {
		return "", err
	}
	return hash, nil
}

func sameVersion(a, b string) bool {
	va, oka := ParseVersion(a)
	vb, okb := ParseVersion(b)
	return oka && okb && va.Compare(vb) == 0
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// findRockspec locates the package's rockspec: at the tree root, else inside
// the tree's single top-level directory (archives that ship one).
func findRockspec(tree string) string {
	if path := findRockspecIn(tree); path != "" {
		return path
	}
	entries, err := os.ReadDir(tree)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			if path := findRockspecIn(filepath.Join(tree, entry.Name())); path != "" {
				return path
			}
		}
	}
	return ""
}

func findRockspecIn(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	found := ""
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		// The conventional <name>-<version>.rockspec, or a plain "rockspec"
		// file as git-hosted projects often name it.
		if !strings.HasSuffix(entry.Name(), ".rockspec") && entry.Name() != "rockspec" {
			continue
		}
		if found == "" {
			found = filepath.Join(dir, entry.Name())
		}
	}
	return found
}

// installModules copies the package's Lua modules into the tree's src dir,
// mapping module names ("pl.strict") to dotted paths (pl/strict.lua). An
// explicit rockspec build table wins; otherwise modules are auto-detected.
// Explicit paths are resolved against the tree and, when the tree is a
// single wrapped directory, against the wrapper — rockspecs are written
// against the tree shape their archive happens to have.
func installModules(tree, src, name string, explicit map[string]string) error {
	if len(explicit) == 0 {
		detected, err := autodetectLuaModules(tree)
		if err != nil {
			return fmt.Errorf("package %s: %v", name, err)
		}
		explicit = detected
	}
	candidates := []string{tree}
	if wrapper := singleSubdir(tree); wrapper != "" {
		candidates = append(candidates, wrapper)
	}
	modules := make([]string, 0, len(explicit))
	for module := range explicit {
		modules = append(modules, module)
	}
	sort.Strings(modules)
	for _, module := range modules {
		if !validModuleName(module) {
			return fmt.Errorf("package %s declares a module with a bad name %q", name, module)
		}
		rel := explicit[module]
		var data []byte
		var err error
		for _, candidate := range candidates {
			from := filepath.Join(candidate, filepath.FromSlash(rel))
			if !contains(candidate, from) || !validRelativePath(rel) {
				return fmt.Errorf("module %q points outside the package (%q)", module, rel)
			}
			if err := rejectSymlinkPath(candidate, from); err != nil {
				return fmt.Errorf("module %q uses an unsafe source path: %v", module, err)
			}
			data, err = os.ReadFile(from)
			if err == nil {
				break
			}
		}
		if err != nil {
			return fmt.Errorf("module %q: cannot read %s: %v", module, rel, err)
		}
		target := modulePath(src, module, rel)
		// The module name comes from the (untrusted) rockspec: the target
		// must stay inside the package's src dir, or a hostile rockspec
		// could write anywhere with a name like "../..".
		if !contains(src, target) {
			return fmt.Errorf("module %q resolves outside the package (%q)", module, target)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// validModuleName accepts Lua module names: identifier segments separated by
// dots ("pl", "pl.strict", "foo.init"). Anything else (empty segments, "..",
// slashes, odd characters) is rejected — the name drives a file path.
func validModuleName(module string) bool {
	if module == "" {
		return false
	}
	for _, seg := range strings.Split(module, ".") {
		if seg == "" || seg == ".." {
			return false
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				return false
			}
		}
	}
	return true
}

// singleSubdir returns the directory when it holds exactly one directory and
// no files (an export wrapper like repo-<sha>/), else "".
func singleSubdir(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		return ""
	}
	return filepath.Join(dir, entries[0].Name())
}

// modulePath maps a module name and its source file to the file under src.
// A source named init.lua keeps the directory form (module pl from
// lua/pl/init.lua installs to src/pl/init.lua, like the builtin backend);
// anything else becomes foo/bar.lua.
func modulePath(src, module, sourceRel string) string {
	dotted := strings.ReplaceAll(module, ".", "/")
	if filepath.Base(sourceRel) == "init.lua" || strings.HasSuffix(module, ".init") {
		return filepath.Join(src, filepath.FromSlash(dotted), "init.lua")
	}
	return filepath.Join(src, filepath.FromSlash(dotted)+".lua")
}

// autodetectLuaModules walks the source tree and maps every .lua file to a
// module name and its file path (relative to tree), like the builtin build
// backend does. Hidden directories and the usual test/doc dirs are skipped.
//
// The module name comes from the path after the last src/, lua/ or lib/
// layout directory; when the tree has none (an export wrapper like
// repo-<sha>/ around the real sources), the wrapper's leading component is
// dropped instead.
func autodetectLuaModules(tree string) (map[string]string, error) {
	modules := map[string]string{}
	wrapper := singleSubdir(tree) != ""
	skip := map[string]bool{
		"test": true, "tests": true, "spec": true, "specs": true,
		"doc": true, "docs": true, "examples": true, "bench": true,
		"benchmarks": true, "t": true,
	}
	err := filepath.WalkDir(tree, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// The walk root itself is exempt: the install works in a hidden
			// temp dir, whose name must not look like a directory to skip.
			if p == tree {
				return nil
			}
			base := d.Name()
			if strings.HasPrefix(base, ".") || skip[base] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".lua") {
			return nil
		}
		rel, err := filepath.Rel(tree, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		comps := strings.Split(rel, "/")
		// The last layout component starts the module name.
		layoutAt := -1
		for i, comp := range comps[:len(comps)-1] {
			if comp == "src" || comp == "lua" || comp == "lib" {
				layoutAt = i
			}
		}
		var nameComps []string
		switch {
		case layoutAt >= 0:
			nameComps = comps[layoutAt+1:]
		case wrapper && len(comps) > 1:
			nameComps = comps[1:]
		default:
			nameComps = comps
		}
		module := strings.Join(nameComps, "/")
		module = strings.TrimSuffix(module, ".lua")
		module = strings.TrimSuffix(module, "/init")
		modules[strings.ReplaceAll(module, "/", ".")] = rel
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(modules) == 0 {
		return nil, fmt.Errorf("no Lua modules found in the source")
	}
	return modules, nil
}

// ---------------------------------------------------------------------------
// URL classification
// ---------------------------------------------------------------------------

// classifyURL normalizes a source URL: github: shorthand expands to GitHub
// (as git), git+ schemes and .git suffixes become plain git URLs, and local
// paths (an existing directory or file, with or without file://) are kept —
// sourceKind decides whether a local source clones like a repository or
// reads like an archive.
func classifyURL(url string) (string, error) {
	switch {
	case strings.HasPrefix(url, "github:"):
		repo := strings.TrimPrefix(url, "github:")
		if !strings.Contains(repo, "/") {
			return "", fmt.Errorf("github: source %q is not owner/repo", url)
		}
		return "https://github.com/" + repo + ".git", nil
	case strings.HasPrefix(url, "git+"):
		return strings.TrimPrefix(url, "git+"), nil
	case strings.HasPrefix(url, "git://"), strings.HasPrefix(url, "ssh://"), strings.HasPrefix(url, "git@"):
		return url, nil
	case strings.HasPrefix(url, "https://"), strings.HasPrefix(url, "http://"):
		return url, nil
	case strings.HasPrefix(url, "file://"):
		return localSource(strings.TrimPrefix(url, "file://"), url)
	case !strings.Contains(url, "://"):
		return localSource(url, url)
	}
	return "", fmt.Errorf("unsupported source URL %q (use https://, git+https://, github:owner/repo or a local path)", url)
}

// localSource accepts a local directory (a git repository) or file (an
// archive) as a source.
func localSource(path, original string) (string, error) {
	if dirExists(path) || fileExists(path) {
		return path, nil
	}
	return "", fmt.Errorf("local source %q does not exist", original)
}

func isGitURL(url string) bool {
	return strings.HasPrefix(url, "git://") || strings.HasPrefix(url, "ssh://") ||
		strings.HasPrefix(url, "git@") || strings.HasSuffix(url, ".git")
}

// sourceKind classifies a source: "git" (clone it), "file" (read a local
// archive) or "url" (download it).
func sourceKind(source string) string {
	switch {
	case isGitURL(source):
		return "git"
	case dirExists(source):
		return "git" // a local repository checks out like one
	case fileExists(source):
		return "file"
	default:
		return "url"
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func directSourceKind(root *rootSource) string {
	return sourceKind(root.url)
}
