package pkgmgr

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// rootLocks serializes package-manager transactions that target the same
// install tree within this process. The lock spans lockfile read, resolution,
// installation and lockfile replacement so concurrent managers cannot drop
// each other's entries.
var rootLocks sync.Map // abs root -> *sync.Mutex

func lockRoot(root string) func() {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	v, _ := rootLocks.LoadOrStore(abs, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// LugVersion is the version of the lug interpreter itself. Packages written
// for lug pin it in their dependencies ("lug >= 0.1") when they rely on
// dialect behavior; the request is checked against this value at install
// time and never fetched — lug satisfies it by existing.
const LugVersion = "0.1.0"

// Manager installs lug packages into one tree on disk and answers queries
// about that tree. One Manager per environment; it is not safe for
// concurrent use.
type Manager struct {
	// Root is the install tree: <root>/lug.lock plus <root>/<name>/<version>
	// per package. Hosts usually point it at a project directory.
	Root string
}

// NewManager returns a manager rooted at root (usually <project>/.lug).
func NewManager(root string) *Manager {
	return &Manager{Root: root}
}

func (m *Manager) client() *http.Client {
	return &http.Client{Timeout: 60 * time.Second}
}

func (m *Manager) cacheDir() string {
	return filepath.Join(m.Root, "cache")
}

func (m *Manager) lockfilePath() string {
	return filepath.Join(m.Root, LockfileName)
}

// AddOptions describes one Add call.
type AddOptions struct {
	// Reqs are dependency requests ("penlight", "penlight@1.2",
	// "penlight >= 1.0, < 2.0"), resolved through the registry.
	Reqs []string
	// URL installs a package directly from an archive URL or a git URL
	// ("https://.../pkg.zip", "git+https://github.com/o/r",
	// "github:owner/repo"). With URL, Req (below) may name and pin it.
	URL string
	// Req is an optional request the URL package must satisfy.
	Req string
	// Tag or Branch pins a git URL; a tag is preferred.
	Tag    string
	Branch string
}

// rootSource is one root of a resolution: a registry request or a direct
// URL/git source.
type rootSource struct {
	req         Req
	hasReq      bool
	url         string
	ref         string
	refIsBranch bool
}

// Add resolves the requests against the registry (and what is already
// installed), downloads what is missing, installs every package into the
// tree, and records it all in the lockfile. It returns the packages the call
// put into (or found in) the tree, install order.
func (m *Manager) Add(ctx context.Context, opts AddOptions) ([]LockedPackage, error) {
	unlock := lockRoot(m.Root)
	defer unlock()
	var roots []rootSource
	if opts.URL != "" {
		root := rootSource{ref: opts.Tag, refIsBranch: false}
		if opts.Branch != "" && opts.Tag == "" {
			root.ref = opts.Branch
			root.refIsBranch = true
		}
		var err error
		root.url, err = classifyURL(opts.URL)
		if err != nil {
			return nil, err
		}
		if opts.Req != "" {
			req, err := ParseReq(opts.Req)
			if err != nil {
				return nil, err
			}
			root.req = req
			root.hasReq = true
		}
		roots = append(roots, root)
	}
	for _, text := range opts.Reqs {
		req, err := ParseReq(text)
		if err != nil {
			return nil, err
		}
		roots = append(roots, rootSource{req: req, hasReq: true})
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("nothing to install: give a request or a URL")
	}

	lock, err := loadLockfile(m.lockfilePath())
	if err != nil {
		return nil, err
	}
	graph, order, err := m.resolve(ctx, roots, lock)
	if err != nil {
		return nil, err
	}

	rootNames := map[string]bool{}
	for _, root := range roots {
		if root.hasReq {
			rootNames[root.req.Name] = true
		} else if node := graphBySource(graph, root); node != nil {
			rootNames[node.name] = true
		}
	}

	var added []LockedPackage
	for _, name := range order {
		node := graph[name]
		if node.reused {
			if _, err := validatePackagePath(m.Root, node.name, node.version.Raw); err != nil {
				return nil, err
			}
			entry := lock.Dependencies[name]
			entry.Entrypoint = entry.Entrypoint || rootNames[name]
			added = append(added, *entry)
			continue
		}
		hash, err := m.installNode(ctx, node)
		if err != nil {
			return nil, err
		}
		deps := node.depNames
		if deps == nil {
			deps = []string{}
		}
		// Only tags are treated as stable cache keys; branches must be fetched again.
		ref := node.ref
		if node.refIsBranch {
			ref = ""
		}
		entry := &LockedPackage{
			Name:         node.name,
			Version:      node.version.Raw,
			Constraint:   node.req.String(),
			Entrypoint:   rootNames[name],
			SourceType:   node.sourceType,
			Source:       node.source,
			Ref:          ref,
			Hash:         hash,
			Dependencies: deps,
		}
		lock.Dependencies[name] = entry
		added = append(added, *entry)
	}
	if err := saveLockfile(m.lockfilePath(), lock); err != nil {
		return nil, err
	}
	return added, nil
}

func graphBySource(graph map[string]*resolved, root rootSource) *resolved {
	for _, node := range graph {
		if node.source == root.url {
			return node
		}
	}
	return nil
}

// Remove uninstalls a package: it must be an entrypoint (added explicitly).
// Packages only it needed are pruned too.
func (m *Manager) Remove(ctx context.Context, name string) ([]string, error) {
	unlock := lockRoot(m.Root)
	defer unlock()
	lock, err := loadLockfile(m.lockfilePath())
	if err != nil {
		return nil, err
	}
	entry, ok := lock.Dependencies[strings.ToLower(name)]
	if !ok {
		return nil, fmt.Errorf("package %q is not installed (see pkg.list())", name)
	}
	if !entry.Entrypoint {
		for _, other := range lock.Dependencies {
			for _, dep := range other.Dependencies {
				if dep == entry.Name {
					return nil, fmt.Errorf("cannot remove %q: it is a dependency of %s; remove that package instead", name, other.Name)
				}
			}
		}
	}
	path, err := validatePackagePath(m.Root, entry.Name, entry.Version)
	if err != nil {
		return nil, err
	}
	if err := os.RemoveAll(path); err != nil {
		return nil, err
	}
	// Drop the package's parent directory when it held only this version.
	if parent := filepath.Dir(packageDir(m.Root, entry.Name, entry.Version)); parent != m.Root {
		if empty, _ := isEmptyDir(parent); empty {
			_ = os.Remove(parent)
		}
	}
	delete(lock.Dependencies, entry.Name)
	removed, err := prune(m.Root, lock)
	if err != nil {
		return nil, err
	}
	if err := saveLockfile(m.lockfilePath(), lock); err != nil {
		return nil, err
	}
	all := append([]string{entry.Name}, removed...)
	sort.Strings(all)
	return all, nil
}

// LockedPackageList returns every installed package in name order.
func (m *Manager) List() ([]LockedPackage, error) {
	unlock := lockRoot(m.Root)
	defer unlock()
	lock, err := loadLockfile(m.lockfilePath())
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(lock.Dependencies))
	for name := range lock.Dependencies {
		names = append(names, name)
	}
	sort.Strings(names)
	list := make([]LockedPackage, 0, len(names))
	for _, name := range names {
		list = append(list, *lock.Dependencies[name])
	}
	return list, nil
}

// PathPatterns returns the package.path additions covering every installed
// package's modules.
func (m *Manager) PathPatterns() ([]string, error) {
	unlock := lockRoot(m.Root)
	defer unlock()
	lock, err := loadLockfile(m.lockfilePath())
	if err != nil {
		return nil, err
	}
	return pathPatterns(m.Root, lock)
}
