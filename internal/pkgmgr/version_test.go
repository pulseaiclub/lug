package pkgmgr

import (
	"testing"
)

func mustVersion(t *testing.T, s string) Version {
	t.Helper()
	v, ok := ParseVersion(s)
	if !ok {
		t.Fatalf("ParseVersion(%q) failed", s)
	}
	return v
}

func TestParseVersion(t *testing.T) {
	valid := []string{"1.0", "1.0.2", "1.0.2-1", "1.0rc1-1", "2.1.0", "scm", "dev", "scm-0"}
	for _, s := range valid {
		if _, ok := ParseVersion(s); !ok {
			t.Errorf("ParseVersion(%q) should parse", s)
		}
	}
	invalid := []string{"", "1..0", "a.b", "1.x-2", "1.0-", "-1"}
	for _, s := range invalid {
		if _, ok := ParseVersion(s); ok {
			t.Errorf("ParseVersion(%q) should not parse", s)
		}
	}
}

func TestVersionCompare(t *testing.T) {
	// less, greater
	order := [][]string{
		{"1.0", "1.0.1"},
		{"1.9", "1.10"},
		{"1.0", "1.0-1"}, // revision breaks the tie
		{"1.0-1", "1.0-2"},
		{"1.0rc1", "1.0"}, // pre-release suffix sorts below the release
		{"1.0rc1", "1.0rc2"},
		{"1.0", "1.0.0-1"},
		{"1.0", "scm"},
		{"dev", "scm"},
		{"1.99.9", "scm-0"},
	}
	for _, pair := range order {
		lo, hi := mustVersion(t, pair[0]), mustVersion(t, pair[1])
		if lo.Compare(hi) >= 0 {
			t.Errorf("%s should sort below %s", pair[0], pair[1])
		}
		if hi.Compare(lo) <= 0 {
			t.Errorf("%s should sort above %s", pair[1], pair[0])
		}
	}
}

func TestConstraintMatches(t *testing.T) {
	cases := []struct {
		constraint string
		version    string
		want       bool
	}{
		// == treats trailing unspecified segments as wildcards (LuaRocks).
		{"== 1.2", "1.2.5-1", true},
		{"== 1.2", "1.3.0", false},
		{"1.2", "1.2.9", true}, // bare version is exact
		{"== 1.0-1", "1.0-1", true},
		{"== 1.0-1", "1.0-2", false},
		{">= 1.0", "1.0.5-1", true},
		{">= 1.0", "0.9", false},
		// > at unspecified precision means "beyond 1.2", i.e. >= 1.3.
		{"> 1.2", "1.2.9-1", false},
		{"> 1.2", "1.3.0", true},
		{"> 1.2", "1.1.0", false},
		{"> 1.2-1", "1.2-2", true},
		{"> 1.2-1", "1.2-1", false},
		// < at unspecified precision means "before this precision".
		{"< 1.2", "1.2.0-1", false},
		{"< 1.2", "1.1.9", true},
		{"<= 1.2", "1.2.0-1", true},
		{"<= 1.2", "1.3", false},
		{"~= 1.5", "1.5", false},
		{"~= 1.5", "1.6", true},
		// ~> is pessimistic (LuaRocks): the second-to-last spelled segment
		// is bumped, so ~> 1.2 covers all of 1.x and ~> 2.1.0 all of 2.1.x.
		{"~> 1.2", "1.2.9-1", true},
		{"~> 1.2", "1.3.0", true},
		{"~> 1.2", "2.0.0", false},
		{"~> 2.1.0", "2.1.5", true},
		{"~> 2.1.0", "2.2.0", false},
		{"~> 2.1.0", "2.1.0-1", true},
		// dev versions match only dev constraints.
		{"scm", "scm-0", true},
		{">= 1.0", "scm", false},
		{"== 1.0", "dev", false},
	}
	for _, tc := range cases {
		c, err := parseConstraint(tc.constraint)
		if err != nil {
			t.Fatalf("parseConstraint(%q): %v", tc.constraint, err)
		}
		if got := c.Matches(mustVersion(t, tc.version)); got != tc.want {
			t.Errorf("%q matches %q = %v, want %v", tc.constraint, tc.version, got, tc.want)
		}
	}
}

func TestParseReq(t *testing.T) {
	cases := []struct {
		text string
		name string
		n    int
	}{
		{"penlight", "penlight", 0},
		{"  Penlight ", "penlight", 0},
		{"penlight@1.2.3-1", "penlight", 1},
		{"penlight >= 1.0, < 2.0", "penlight", 2},
		{"lua-resty-http", "lua-resty-http", 0},
		{"foo 1.0", "foo", 1},
		{"foo@scm", "foo", 1},
		{"_hidden", "_hidden", 0},
	}
	for _, tc := range cases {
		req, err := ParseReq(tc.text)
		if err != nil {
			t.Fatalf("ParseReq(%q): %v", tc.text, err)
		}
		if req.Name != tc.name {
			t.Errorf("ParseReq(%q).Name = %q, want %q", tc.text, req.Name, tc.name)
		}
		if len(req.Constraints) != tc.n {
			t.Errorf("ParseReq(%q) has %d constraints, want %d", tc.text, len(req.Constraints), tc.n)
		}
	}
	for _, bad := range []string{"", "1.0", "@1.0", "foo >=", "foo >= x", "foo ==", "foo ~>"} {
		if _, err := ParseReq(bad); err == nil {
			t.Errorf("ParseReq(%q) should fail", bad)
		}
	}
}

func TestReqMatches(t *testing.T) {
	req, err := ParseReq("foo >= 1.0, < 2.0")
	if err != nil {
		t.Fatal(err)
	}
	if !req.Matches(mustVersion(t, "1.5-1")) || req.Matches(mustVersion(t, "2.0")) {
		t.Error("range request matched the wrong versions")
	}
	any, err := ParseReq("foo")
	if err != nil {
		t.Fatal(err)
	}
	if any.Matches(mustVersion(t, "scm")) {
		t.Error("a bare request should not match dev versions")
	}
	dev, err := ParseReq("foo@scm")
	if err != nil {
		t.Fatal(err)
	}
	if !dev.Matches(mustVersion(t, "scm-1")) {
		t.Error("foo@scm should match the scm dev version")
	}
}

func TestLatestMatch(t *testing.T) {
	versions := []Version{
		mustVersion(t, "1.0.2-1"),
		mustVersion(t, "1.13.1-1"),
		mustVersion(t, "1.9-1"),
		mustVersion(t, "scm-0"),
	}
	req, _ := ParseReq("p >= 1.10")
	got, ok := LatestMatch(versions, req)
	if !ok || got.Raw != "1.13.1-1" {
		t.Errorf("LatestMatch = %v, %v; want 1.13.1-1", got.Raw, ok)
	}
	if _, ok := LatestMatch(nil, req); ok {
		t.Error("LatestMatch over no versions should fail")
	}
}
