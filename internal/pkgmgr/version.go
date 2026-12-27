// Package pkgmgr implements lug's package manager engine: dependency request
// parsing, version resolution against a LuaRocks-compatible registry, rock
// downloading and unpacking, and installation of pure-Lua packages into a
// versioned tree with a lockfile. The runtime package binds this engine to
// the pkg library; the engine itself knows nothing about Lua values.
package pkgmgr

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// seg is one dot-separated segment of a version: a number with an optional
// alphabetic suffix ("2" in 1.2rc1).
type seg struct {
	Num int64
	Suf string
}

// Version is a parsed LuaRocks-style version: dotted numeric segments, an
// optional alphabetic suffix on the last segment (1.0rc1), an optional spec
// revision after '-' (1.0.2-1), or a dev revision ("scm", "dev"). Dev
// versions sort above every released version and match only dev requests.
type Version struct {
	Segs []seg
	Rev  int64
	Dev  string // "scm", "dev" or ""
	Raw  string
}

func parseSegs(text string) ([]seg, bool) {
	parts := strings.Split(text, ".")
	segs := make([]seg, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			return nil, false
		}
		i := 0
		for i < len(part) && part[i] >= '0' && part[i] <= '9' {
			i++
		}
		num, err := strconv.ParseInt(part[:i], 10, 64)
		if err != nil || i == 0 {
			return nil, false
		}
		suf := part[i:]
		for _, r := range suf {
			// A suffix like "rc1" or "beta2" is letters and digits; a digit
			// prefix would have been consumed as the number above.
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
				return nil, false
			}
		}
		segs = append(segs, seg{Num: num, Suf: suf})
	}
	return segs, true
}

// ParseVersion parses a LuaRocks-style version like "1.0.2", "1.0.2-1",
// "1.0rc1-1" or a dev version "scm-1"/"dev".
func ParseVersion(text string) (Version, bool) {
	v := Version{Raw: text}
	s := strings.TrimSpace(text)
	if s == "" {
		return v, false
	}
	// A dev revision: "scm", "dev", optionally with -<digits>.
	if i := strings.IndexByte(s, '-'); i >= 0 {
		head, tail := s[:i], s[i+1:]
		if tail != "" && isDigits(tail) {
			v.Rev, _ = strconv.ParseInt(tail, 10, 64)
			s = head
		}
	}
	switch strings.ToLower(s) {
	case "scm", "dev":
		v.Dev = strings.ToLower(s)
		v.Segs = []seg{{Num: 1}}
		return v, true
	}
	// A trailing -<digits> that survived the dev check is the spec revision.
	if i := strings.LastIndexByte(s, '-'); i > 0 && isDigits(s[i+1:]) {
		v.Rev, _ = strconv.ParseInt(s[i+1:], 10, 64)
		s = s[:i]
	}
	segs, ok := parseSegs(s)
	if !ok {
		return Version{}, false
	}
	v.Segs = segs
	return v, true
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func cmpSegs(a, b []seg) int {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		var x, y seg
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x.Num != y.Num {
			if x.Num < y.Num {
				return -1
			}
			return 1
		}
		switch {
		case x.Suf == y.Suf:
		case x.Suf == "":
			return 1 // a release sorts above its pre-release suffixes (1.0 > 1.0rc1)
		case y.Suf == "":
			return -1
		default:
			if x.Suf < y.Suf {
				return -1
			}
			return 1
		}
	}
	return 0
}

// Compare orders two concrete versions; dev versions sort above released ones.
func (v Version) Compare(o Version) int {
	switch {
	case v.Dev != "" && o.Dev != "":
		if v.Dev == o.Dev {
			if v.Rev < o.Rev {
				return -1
			}
			if v.Rev > o.Rev {
				return 1
			}
			return 0
		}
		if v.Dev == "scm" {
			return 1
		}
		return -1
	case v.Dev != "":
		return 1
	case o.Dev != "":
		return -1
	}
	if c := cmpSegs(v.Segs, o.Segs); c != 0 {
		return c
	}
	switch {
	case v.Rev < o.Rev:
		return -1
	case v.Rev > o.Rev:
		return 1
	}
	return 0
}

// Constraint is one comparator. A constraint version with fewer segments than
// a candidate acts as a wildcard on the trailing segments (== 1.2 matches
// 1.2.5), the way LuaRocks reads constraints.
type Constraint struct {
	Op     string // "==", ">=", ">", "<=", "<", "~=", "~>", or "dev"
	Ver    Version
	HasRev bool // the constraint spelled an explicit -<digits> revision
}

func (c Constraint) String() string {
	if c.Op == "dev" {
		return "== " + c.Ver.Dev
	}
	return c.Op + " " + c.Ver.Raw
}

// Matches reports whether the concrete version v satisfies the constraint.
// The rules follow LuaRocks: trailing unspecified segments are wildcards
// for ==, >=, <=; > and < at unspecified precision mean "a strictly
// greater/lesser specified prefix".
func (c Constraint) Matches(v Version) bool {
	if c.Op == "dev" {
		return v.Dev == c.Ver.Dev
	}
	if v.Dev != "" {
		return false // dev versions match only dev constraints
	}
	// ~> is >= min, < bumped, where bumped raises the second-to-last
	// spelled segment (LuaRocks: ~> 1.2 == >= 1.2, < 2.0; ~> 2.1.0 ==
	// >= 2.1.0, < 2.2.0).
	if c.Op == "~>" {
		bumped := c.Ver
		bumped.Segs = append([]seg(nil), bumped.Segs...) // Ver.Segs is shared
		last := len(bumped.Segs) - 1
		if last > 0 {
			bumped.Segs[last-1].Num++
			bumped.Segs[last-1].Suf = ""
			bumped.Segs = bumped.Segs[:last]
		} else {
			bumped.Segs[last].Num++
			bumped.Segs[last].Suf = ""
		}
		bumped.Rev = 0
		bumped.Raw = ""
		return Constraint{Op: ">=", Ver: c.Ver, HasRev: c.HasRev}.Matches(v) &&
			Constraint{Op: "<", Ver: bumped}.Matches(v)
	}
	// Compare the version's leading segments against the spelled ones; the
	// version's extra trailing segments are wildcards (== 1.2 matches
	// 1.2.5-1), the way LuaRocks reads constraints.
	n := len(c.Ver.Segs)
	cmp := cmpSegs(trunc(v.Segs, n), c.Ver.Segs)
	switch c.Op {
	case "==":
		if cmp != 0 {
			return false
		}
		return !c.HasRev || v.Rev == c.Ver.Rev
	case "~=":
		return cmp != 0 || (c.HasRev && v.Rev != c.Ver.Rev)
	case ">=":
		return cmp >= 0
	case "<=":
		return cmp <= 0
	case ">", "<":
		if cmp != 0 {
			if c.Op == ">" {
				return cmp > 0
			}
			return cmp < 0
		}
		// Equal on the spelled prefix: only an explicit revision breaks the
		// tie ("== 1.0-1" style); otherwise the tie matches neither operator
		// ("> 1.2" means "beyond 1.2", i.e. >= 1.3).
		if !c.HasRev {
			return false
		}
		if c.Op == ">" {
			return v.Rev > c.Ver.Rev
		}
		return v.Rev < c.Ver.Rev
	}
	return false
}

func trunc(s []seg, n int) []seg {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// Req is a parsed dependency request: a package name plus version
// constraints. "penlight", "penlight@1.2", "penlight >= 1.0, < 2.0" and
// "penlight 1.0" (bare versions are exact) all parse.
type Req struct {
	Name        string // lowercase, as registry keys are
	Raw         string
	Constraints []Constraint // empty = any released version
}

// ParseReq parses a dependency request. The name is lowercased; constraints
// are a comma-separated list of [op] version, where a missing operator means
// ==. "@version" is shorthand for an exact constraint.
func ParseReq(text string) (Req, error) {
	req := Req{Raw: text}
	s := strings.TrimSpace(text)
	if s == "" {
		return req, fmt.Errorf("empty dependency request")
	}
	i := 0
	for i < len(s) && isNameByte(s[i]) {
		i++
	}
	name := s[:i]
	if name == "" || !isNameStart(name[0]) {
		return req, fmt.Errorf("bad dependency request %q: no package name", text)
	}
	rest := strings.TrimSpace(s[i:])
	req.Name = strings.ToLower(name)

	if rest == "" {
		return req, nil
	}
	if strings.HasPrefix(rest, "@") {
		c, err := parseConstraint("==" + strings.TrimSpace(rest[1:]))
		if err != nil {
			return req, fmt.Errorf("bad dependency request %q: %v", text, err)
		}
		req.Constraints = []Constraint{c}
		return req, nil
	}
	for _, part := range strings.Split(rest, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		c, err := parseConstraint(part)
		if err != nil {
			return req, fmt.Errorf("bad dependency request %q: %v", text, err)
		}
		req.Constraints = append(req.Constraints, c)
	}
	if len(req.Constraints) == 0 {
		return req, fmt.Errorf("bad dependency request %q: no version constraints", text)
	}
	return req, nil
}

func isNameStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isNameByte(b byte) bool {
	return isNameStart(b) || (b >= '0' && b <= '9') || b == '-' || b == '.'
}

func parseConstraint(text string) (Constraint, error) {
	var c Constraint
	ops := []string{"==", "~=", "!=", ">=", "<=", "~>", ">", "<", "="}
	for _, op := range ops {
		if strings.HasPrefix(text, op) {
			ver, hasRev, err := parseConstraintVersion(strings.TrimSpace(text[len(op):]))
			if err != nil {
				return c, err
			}
			if op == "=" {
				op = "=="
			}
			if op == "!=" {
				op = "~="
			}
			if ver.Dev != "" {
				return Constraint{Op: "dev", Ver: ver}, nil
			}
			return Constraint{Op: op, Ver: ver, HasRev: hasRev}, nil
		}
	}
	// No operator: a bare version is exact, a dev name selects dev versions.
	ver, hasRev, err := parseConstraintVersion(text)
	if err != nil {
		return c, err
	}
	if ver.Dev != "" {
		return Constraint{Op: "dev", Ver: ver}, nil
	}
	return Constraint{Op: "==", Ver: ver, HasRev: hasRev}, nil
}

// parseConstraintVersion parses the version side of a constraint, reporting
// whether an explicit -<digits> revision was spelled out.
func parseConstraintVersion(text string) (Version, bool, error) {
	hasRev := false
	s := strings.TrimSpace(text)
	if i := strings.LastIndexByte(s, '-'); i > 0 && isDigits(s[i+1:]) {
		if head := strings.ToLower(s[:i]); head != "scm" && head != "dev" {
			hasRev = true
		}
	}
	ver, ok := ParseVersion(s)
	if !ok {
		return Version{}, false, fmt.Errorf("bad version %q", text)
	}
	return ver, hasRev, nil
}

// Matches reports whether the version satisfies every constraint of the
// request. A request without constraints matches any released version.
func (r Req) Matches(v Version) bool {
	if len(r.Constraints) == 0 {
		return v.Dev == ""
	}
	for _, c := range r.Constraints {
		if !c.Matches(v) {
			return false
		}
	}
	return true
}

func (r Req) String() string {
	if len(r.Constraints) == 0 {
		return r.Name
	}
	parts := make([]string, len(r.Constraints))
	for i, c := range r.Constraints {
		parts[i] = c.String()
	}
	return r.Name + " " + strings.Join(parts, ", ")
}

// LatestMatch returns the highest released version satisfying the request,
// dev versions only when the request names one.
func LatestMatch(versions []Version, req Req) (Version, bool) {
	sorted := make([]Version, len(versions))
	copy(sorted, versions)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Compare(sorted[j]) > 0 })
	for _, v := range sorted {
		if req.Matches(v) {
			return v, true
		}
	}
	return Version{}, false
}
