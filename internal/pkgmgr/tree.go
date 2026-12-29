package pkgmgr

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// LockfileName is the tree's lockfile, next to the installed packages. It
// records exactly what is installed (versions, sources, hashes, dependency
// edges), so installs are reproducible and removal can prune orphans.
const LockfileName = "lug.lock"

// lockVersion is the lockfile format version; a different major version is
// rejected rather than misread.
const lockVersion = 1

// LockedPackage is one installed package in the lockfile.
type LockedPackage struct {
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Constraint   string   `json:"constraint,omitempty"` // the request that pulled it in
	Entrypoint   bool     `json:"entrypoint"`           // explicitly added, not a transitive dependency
	SourceType   string   `json:"source_type"`          // "rock", "rockspec", "url" or "git"
	Source       string   `json:"source"`               // the rock/rockspec/archive URL, or the git URL
	Hash         string   `json:"hash,omitempty"`       // sha256-... of the downloaded bytes, or a git commit
	Dependencies []string `json:"dependencies"`         // names of the packages it needs (sans lua)
}

// Lockfile is the on-disk lockfile.
type Lockfile struct {
	Version      int                       `json:"version"`
	Dependencies map[string]*LockedPackage `json:"dependencies"`
}

func newLockfile() *Lockfile {
	return &Lockfile{Version: lockVersion, Dependencies: map[string]*LockedPackage{}}
}

func loadLockfile(path string) (*Lockfile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return newLockfile(), nil
		}
		return nil, fmt.Errorf("cannot read %s: %v", path, err)
	}
	var lock Lockfile
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, fmt.Errorf("cannot parse %s: %v", path, err)
	}
	if lock.Version != lockVersion {
		return nil, fmt.Errorf("%s has unsupported format version %d (want %d); delete the install tree to rebuild it", path, lock.Version, lockVersion)
	}
	if lock.Dependencies == nil {
		lock.Dependencies = map[string]*LockedPackage{}
	}
	for key, entry := range lock.Dependencies {
		if entry == nil || key != strings.ToLower(key) || !validPackageName(key) || entry.Name != key || !validPackageName(entry.Name) || !validPackageVersion(entry.Version) {
			return nil, fmt.Errorf("%s contains an invalid package or version path", path)
		}
		if !validPackageName(entry.Name) || !validPackageVersion(entry.Version) {
			return nil, fmt.Errorf("%s contains an invalid package path", path)
		}
		for _, dep := range entry.Dependencies {
			if !validPackageName(dep) {
				return nil, fmt.Errorf("%s contains an invalid dependency name %q", path, dep)
			}
		}
	}
	return &lock, nil
}

func saveLockfile(path string, lock *Lockfile) error {
	lock.Version = lockVersion
	data, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// Write through a unique sibling temp file so a crash cannot leave a
	// torn lockfile behind, and two environments sharing one tree cannot
	// clobber each other's temp file.
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op after a successful rename
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// packageDir is one installed package: <root>/<name>/<version>.
func packageDir(root, name, version string) string {
	path := filepath.Join(root, name, version)
	if !contains(root, path) {
		return filepath.Join(root, "__invalid_package_path__")
	}
	return path
}

func validatePackagePath(root, name, version string) (string, error) {
	if !validPackageName(name) || !validPackageVersion(version) {
		return "", fmt.Errorf("invalid package path %q/%q", name, version)
	}
	path := packageDir(root, name, version)
	if !contains(root, path) {
		return "", fmt.Errorf("package path escapes root")
	}
	if err := rejectSymlinkPath(root, path); err != nil {
		return "", err
	}
	return path, nil
}

// srcDir is where a package's Lua modules are installed.
func srcDir(root, name, version string) string {
	return filepath.Join(packageDir(root, name, version), "src")
}

// installed is one installed package as reported to the caller.
type installed struct {
	Name    string
	Version string
	Reused  bool // already present before this operation
}

// prune removes every installed package no longer reachable from an
// entrypoint, deleting their directories and lockfile entries. It returns the
// names removed.
func prune(root string, lock *Lockfile) ([]string, error) {
	keep := reachable(lock)
	var removed []string
	for name, entry := range lock.Dependencies {
		if keep[name] {
			continue
		}
		path, err := validatePackagePath(root, name, entry.Version)
		if err != nil {
			return removed, err
		}
		if err := os.RemoveAll(path); err != nil {
			return removed, err
		}
		// Also drop the package's parent directory when it held only this
		// version.
		parent := filepath.Dir(packageDir(root, name, entry.Version))
		if empty, _ := isEmptyDir(parent); empty {
			os.Remove(parent)
		}
		delete(lock.Dependencies, name)
		removed = append(removed, name)
	}
	sort.Strings(removed)
	return removed, nil
}

// reachable returns the package names reachable from the lockfile's
// entrypoints (the entrypoints themselves included).
func reachable(lock *Lockfile) map[string]bool {
	keep := map[string]bool{}
	var visit func(name string)
	visit = func(name string) {
		if keep[name] {
			return
		}
		entry, ok := lock.Dependencies[name]
		if !ok {
			return
		}
		keep[name] = true
		for _, dep := range entry.Dependencies {
			visit(dep)
		}
	}
	for name, entry := range lock.Dependencies {
		if entry.Entrypoint {
			visit(name)
		}
	}
	return keep
}

func isEmptyDir(path string) (bool, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return false, err
	}
	return len(entries) == 0, nil
}

// pathPatterns builds the package.path additions for the tree: one src/?.lua
// and src/?/init.lua pair per installed package, in name order. Every package
// path is revalidated against the tree, so a lockfile entry cannot redirect
// module loading through a symlink or outside root.
func pathPatterns(root string, lock *Lockfile) ([]string, error) {
	names := make([]string, 0, len(lock.Dependencies))
	for name := range lock.Dependencies {
		names = append(names, name)
	}
	sort.Strings(names)
	var patterns []string
	for _, name := range names {
		entry := lock.Dependencies[name]
		if _, err := validatePackagePath(root, name, entry.Version); err != nil {
			return nil, err
		}
		src := srcDir(root, name, entry.Version)
		patterns = append(patterns,
			filepath.ToSlash(filepath.Join(src, "?.lua")),
			filepath.ToSlash(filepath.Join(src, "?", "init.lua")),
		)
	}
	return patterns, nil
}
