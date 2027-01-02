package pkgmgr

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// resolved is one node of the dependency graph: a package version that
// satisfies a request, with its own dependencies and the source to fetch.
type resolved struct {
	req         Req // the request that pulled it in (zero for bare URL roots)
	name        string
	version     Version
	deps        []Req       // interpreter constraints and already-installed packages
	sourceDeps  []SourceDep // dependencies fetched from a source
	depNames    []string    // resolved dependency names (for the lockfile)
	source      string      // the git remote or archive this package comes from
	sourceType  string      // "git", "file" or "url"
	ref         string      // git tag or branch for git sources
	refIsBranch bool
	reused      bool // already installed; nothing to fetch or build
}

// resolve builds the dependency graph for the roots. Every package must be
// written for lug (its rockspec declares a satisfiable "lug >= x.y" and no
// "lua" interpreter dependency). A dependency resolves from what is already
// installed; a source dependency ({ url = ..., tag = ... }) is fetched.
// Diamonds deduplicate to one node per package — an already-resolved package
// must also satisfy any other request for it, or resolution fails with a
// version conflict. order lists the node names dependencies-first.
func (m *Manager) resolve(ctx context.Context, roots []rootSource, lock *Lockfile) (graph map[string]*resolved, order []string, err error) {
	graph = map[string]*resolved{}

	// visit resolves one request (or one source root) and its transitive
	// dependencies. It returns the node's name.
	var visit func(req Req, direct *rootSource) (string, error)
	visit = func(req Req, direct *rootSource) (string, error) {
		var node *resolved
		if direct != nil {
			// An installed package whose lockfile entry pins this Git source
			// to the same tag is reused without fetching.
			if entry, version := m.reusableGitEntry(lock, direct); entry != nil {
				if existing, ok := graph[entry.Name]; ok {
					if err := checkConflict(existing, req); err != nil {
						return "", err
					}
					return entry.Name, nil
				}
				node = &resolved{req: req, name: entry.Name, version: version, source: direct.url, reused: true}
				graph[entry.Name] = node
				for _, dep := range entry.Dependencies {
					node.deps = append(node.deps, Req{Name: dep})
				}
			}
			if node != nil {
				for _, dep := range node.deps {
					depName, err := visit(dep, nil)
					if err != nil {
						return "", err
					}
					node.depNames = append(node.depNames, depName)
				}
				order = append(order, node.name)
				return node.name, nil
			}
			// A source root: its identity comes from the rockspec inside,
			// so fetch it before deduplicating.
			spec, err := m.fetchDirectSpec(ctx, direct)
			if err != nil {
				return "", err
			}
			if err := m.checkDialect(spec); err != nil {
				return "", err
			}
			name := spec.Name
			if direct.hasReq {
				if direct.req.Name != name {
					return "", fmt.Errorf("the package at %s is %q, but the request was for %q", direct.url, name, direct.req.Name)
				}
				req = direct.req
			} else {
				req = Req{Name: name}
			}
			if existing, ok := graph[name]; ok {
				if err := checkConflict(existing, req); err != nil {
					return "", err
				}
				return name, nil
			}
			node = &resolved{
				req:         req,
				name:        name,
				source:      direct.url,
				sourceType:  directSourceKind(direct),
				ref:         direct.ref,
				refIsBranch: direct.refIsBranch,
			}
			if v, ok := ParseVersion(spec.Version); ok {
				node.version = v
			}
			if direct.hasReq && len(direct.req.Constraints) > 0 && !direct.req.Matches(node.version) {
				return "", fmt.Errorf("the package at %s is version %s, which does not satisfy %q",
					direct.url, node.version.Raw, direct.req.String())
			}
			// Installed under this name already: replacing it is fine when
			// the request tolerates the installed version; a pin that
			// excludes it is a conflict.
			if entry := lock.Dependencies[name]; entry != nil {
				if v, ok := ParseVersion(entry.Version); ok && len(req.Constraints) > 0 && !req.Matches(v) {
					return "", fmt.Errorf("package %s %s is installed, which does not satisfy %q; run pkg.remove(%q) first",
						entry.Name, entry.Version, req.String(), name)
				}
			}
			node.deps = spec.Deps
			node.sourceDeps = spec.SourceDeps
			// The rockspec is re-read (the source is cached) at install.
			graph[name] = node
		} else {
			if existing, ok := graph[req.Name]; ok {
				if err := checkConflict(existing, req); err != nil {
					return "", err
				}
				return req.Name, nil
			}
			// A name without a source can only refer to a package that is
			// already installed.
			if entry := lock.Dependencies[req.Name]; entry != nil {
				v, ok := ParseVersion(entry.Version)
				if !ok || !req.Matches(v) {
					return "", fmt.Errorf("package %s %s is installed, which does not satisfy %q; run pkg.remove(%q) first",
						entry.Name, entry.Version, req.String(), entry.Name)
				}
				node = &resolved{req: req, name: entry.Name, version: v, reused: true}
				graph[req.Name] = node
				for _, dep := range entry.Dependencies {
					node.deps = append(node.deps, Req{Name: dep})
				}
			} else {
				return "", fmt.Errorf("package %q is not installed; lug packages are installed from a source: pkg.add{ url = ... }", req.Name)
			}
		}

		for _, dep := range node.deps {
			// "lug" is the interpreter itself, never fetched; its version
			// pin was checked with the rest of the rockspec's interpreter
			// dependencies.
			if strings.ToLower(dep.Name) == "lug" {
				if err := m.checkLugVersion(dep); err != nil {
					return "", err
				}
				continue
			}
			depName, err := visit(dep, nil)
			if err != nil {
				return "", err
			}
			node.depNames = append(node.depNames, depName)
		}
		for _, sdep := range node.sourceDeps {
			direct := &rootSource{req: sdep.Req, hasReq: true, ref: sdep.Tag, refIsBranch: false}
			if sdep.Branch != "" && sdep.Tag == "" {
				direct.ref = sdep.Branch
				direct.refIsBranch = true
			}
			direct.url, err = classifyURL(sdep.URL)
			if err != nil {
				return "", err
			}
			depName, err := visit(sdep.Req, direct)
			if err != nil {
				return "", err
			}
			node.depNames = append(node.depNames, depName)
		}
		order = append(order, node.name)
		return node.name, nil
	}

	for _, root := range roots {
		var direct *rootSource
		if root.url != "" {
			direct = &root
		}
		if _, err := visit(root.req, direct); err != nil {
			return nil, nil, err
		}
	}
	return graph, order, nil
}

// reusableGitEntry returns the lockfile entry (with its parsed version) that
// a direct Git source can reuse without fetching: the entry must be an
// installed Git source recorded from the same URL and tag, with a hash, its
// installed tree must still be present and sane, and its version must
// satisfy the request. Only tags are stable cache keys — branches and
// unpinned sources may have changed since the last add, so they are always
// fetched.
func (m *Manager) reusableGitEntry(lock *Lockfile, direct *rootSource) (*LockedPackage, Version) {
	if direct.ref == "" || direct.refIsBranch {
		return nil, Version{}
	}
	for _, entry := range lock.Dependencies {
		if entry.SourceType != "git" || entry.Source != direct.url || entry.Ref != direct.ref || entry.Hash == "" ||
			(direct.hasReq && (direct.req.Name != entry.Name || !lockedMatches(entry, direct.req))) {
			continue
		}
		path, err := validatePackagePath(m.Root, entry.Name, entry.Version)
		if err != nil {
			break
		}
		if err := rejectSymlinkPath(m.Root, filepath.Join(path, "src")); err != nil || !dirExists(filepath.Join(path, "src")) {
			break
		}
		v, ok := ParseVersion(entry.Version)
		if !ok {
			break
		}
		return entry, v
	}
	return nil, Version{}
}

func lockedMatches(entry *LockedPackage, req Req) bool {
	v, ok := ParseVersion(entry.Version)
	return ok && req.Matches(v)
}

// checkConflict verifies that an already-resolved node also satisfies the new
// request; otherwise two roots demand incompatible versions of one package.
func checkConflict(node *resolved, req Req) error {
	if node.reused && len(req.Constraints) > 0 && !req.Matches(node.version) {
		return fmt.Errorf("package %s %s is installed, which does not satisfy %q; run pkg.remove(%q) first",
			node.name, node.version.Raw, req.String(), node.name)
	}
	if !node.reused && len(req.Constraints) > 0 && !req.Matches(node.version) {
		return fmt.Errorf("version conflict on %s: resolved %s, but %q was also requested",
			node.name, node.version.Raw, req.String())
	}
	return nil
}

// checkDialect is the lug-only gate, run on every package's rockspec before
// anything is installed: the package must pin the interpreter ("lug >= x.y")
// and must not carry a "lua" dependency (a luarocks-style package, which lug
// does not install).
func (m *Manager) checkDialect(spec *Rockspec) error {
	hasLug := false
	for _, dep := range spec.Deps {
		switch strings.ToLower(dep.Name) {
		case "lua":
			return fmt.Errorf("package %s declares a Lua interpreter dependency (%q): lug installs only packages written for lug, which pin \"lug >= x.y\" instead",
				spec.Name, dep.String())
		case "lug":
			hasLug = true
			if err := m.checkLugVersion(dep); err != nil {
				return err
			}
		}
	}
	if !hasLug {
		return fmt.Errorf("package %s declares no lug dependency (dependencies = { \"lug >= x.y\" }): only packages written for lug can be installed",
			spec.Name)
	}
	return nil
}

// checkLugVersion verifies a dependency request against "lug", the
// interpreter's own version: lug packages pin dialect requirements with
// "lug >= x.y".
func (m *Manager) checkLugVersion(req Req) error {
	v, ok := ParseVersion(LugVersion)
	if !ok || !req.Matches(v) {
		return fmt.Errorf("this package needs %q, but this lug is version %s", req.String(), LugVersion)
	}
	return nil
}

// fetchDirectSpec downloads a direct source root just far enough to read its
// rockspec (name, version, dependencies, build).
func (m *Manager) fetchDirectSpec(ctx context.Context, root *rootSource) (*Rockspec, error) {
	work, err := os.MkdirTemp("", "lug-spec-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(work) }()
	switch sourceKind(root.url) {
	case "git":
		if _, err := gitClone(ctx, root.url, root.ref, work); err != nil {
			return nil, err
		}
	case "file":
		data, err := os.ReadFile(root.url)
		if err != nil {
			return nil, err
		}
		if err := unpackArchive(data, work); err != nil {
			return nil, err
		}
	default:
		data, err := getURL(ctx, m.client(), m.cacheDir(), root.url)
		if err != nil {
			return nil, err
		}
		if err := unpackArchive(data, work); err != nil {
			return nil, err
		}
	}
	return m.specFromTree(work)
}

// specFromTree reads the rockspec of an unpacked source tree. A tree without
// one is not a lug package: only repositories carrying a rockspec can be
// installed.
func (m *Manager) specFromTree(tree string) (*Rockspec, error) {
	rockspecPath := findRockspec(tree)
	if rockspecPath == "" {
		return nil, fmt.Errorf("no rockspec found in the source: only lug packages (a rockspec plus src/ modules) can be installed")
	}
	data, err := os.ReadFile(rockspecPath)
	if err != nil {
		return nil, err
	}
	spec, err := ParseRockspec(data, filepath.Base(rockspecPath))
	if err != nil {
		return nil, err
	}
	if err := m.checkDialect(spec); err != nil {
		return nil, err
	}
	return spec, nil
}
