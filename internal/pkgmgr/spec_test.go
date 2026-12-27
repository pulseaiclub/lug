package pkgmgr

import (
	"strings"
	"testing"
)

const sampleRockspec = `-- a well-behaved pure-Lua rockspec
rockspec_format = "3.0"
package = "Penlight"
version = "1.13.1-1"
local base = "git://github.com/lunarmodules/"
source = {
   url = base .. "Penlight.git",
   tag = "1.13.1",
   dir = "Penlight-1.13.1"
}
dependencies = {
   "lua >= 5.1",
   "luafilesystem >= 1.6.3, < 2.0"
}
build = {
   type = "builtin",
   modules = {
      pl = "lua/pl/init.lua",
      ["pl.strict"] = "lua/pl/strict.lua"
   }
}
`

const sampleManifest = `repository = {
   penlight = {
      ["1.9.2-1"] = { "rockspec" },
      ["1.13.1-1"] = { "src", "linux-x86_64" },
      ["2.0.0-1"] = { "all" },
      ["scm-0"] = { "src" },
   },
   lpeg = {
      ["1.0.2-1"] = { "src", "linux-x86_64" },
   },
}
dependencies = {
   lua = { ["5.1"] = { "x" } }
}
`

func TestParseRockspec(t *testing.T) {
	spec, err := ParseRockspec([]byte(sampleRockspec), "penlight-1.13.1-1.rockspec")
	if err != nil {
		t.Fatalf("ParseRockspec: %v", err)
	}
	if spec.Name != "penlight" {
		t.Errorf("Name = %q", spec.Name)
	}
	if spec.Version != "1.13.1-1" {
		t.Errorf("Version = %q", spec.Version)
	}
	if spec.Source.URL != "git://github.com/lunarmodules/Penlight.git" {
		t.Errorf("Source.URL = %q (local + concat not evaluated)", spec.Source.URL)
	}
	if spec.Source.Tag != "1.13.1" || spec.Source.Dir != "Penlight-1.13.1" {
		t.Errorf("Source.Tag/Dir = %q/%q", spec.Source.Tag, spec.Source.Dir)
	}
	if len(spec.Deps) != 2 {
		t.Fatalf("Deps = %v, want 2 entries", spec.Deps)
	}
	if spec.Deps[0].Name != "lua" || spec.Deps[1].Name != "luafilesystem" {
		t.Errorf("Deps order/names = %v", spec.Deps)
	}
	if len(spec.Deps[1].Constraints) != 2 {
		t.Errorf("luafilesystem should carry two constraints")
	}
	if spec.Build.Native {
		t.Error("a builtin rockspec is not native")
	}
	if len(spec.Build.LuaModules) != 2 || spec.Build.LuaModules["pl.strict"] != "lua/pl/strict.lua" {
		t.Errorf("Build.LuaModules = %v", spec.Build.LuaModules)
	}
}

func TestParseRockspecNative(t *testing.T) {
	native := `package = "lpeg"
version = "1.0.2-1"
source = { url = "http://example.com/lpeg-1.0.2.tar.gz", dir = "lpeg-1.0.2" }
dependencies = { "lua >= 5.1" }
build = {
   type = "builtin",
   modules = { ["lpeg"] = "lpeg.c" }
}
`
	spec, err := ParseRockspec([]byte(native), "lpeg-1.0.2-1.rockspec")
	if err != nil {
		t.Fatal(err)
	}
	if !spec.Build.Native {
		t.Error("a rockspec with C modules should be detected as native")
	}
	make := strings.Replace(native, `"builtin"`, `"make"`, 1)
	spec, err = ParseRockspec([]byte(make), "x-1.rockspec")
	if err != nil {
		t.Fatal(err)
	}
	if !spec.Build.Native {
		t.Error("a make backend should be detected as native")
	}
}

func TestParseRockspecOldInstallFormat(t *testing.T) {
	spec, err := ParseRockspec([]byte(`package = "x"
version = "1.0-1"
dependencies = { "x-dep 1.0" }
build = {
   type = "builtin",
   install = {
      lua = { x = "src/x.lua" },
      lib = { y = "src/y.c" }
   }
}
`), "x-1.rockspec")
	if err != nil {
		t.Fatal(err)
	}
	if !spec.Build.Native {
		t.Error("build.install.lib entries are native")
	}
	if spec.Build.LuaModules["x"] != "src/x.lua" {
		t.Errorf("install.lua not read: %v", spec.Build.LuaModules)
	}
}

func TestParseRockspecRejectsCode(t *testing.T) {
	// A manifest that calls functions, defines functions or loops is
	// rejected: the evaluator walks constants only, so it cannot run or hang.
	hostile := []string{
		`repository = {} os.execute("rm -rf /")`,
		`package = "x" local f = function() return 1 end package2 = f`,
		`package = "x" for i = 1, 10 do end`,
		`package = "x" while true do end`,
		`package = "x" if require("os") then end`,
		`package = "x" version = "1.0" .. os.getenv("HOME")`,
	}
	for _, src := range hostile {
		if _, err := ParseRockspec([]byte(src), "hostile.rockspec"); err == nil {
			t.Errorf("rockspec %q should be rejected", src)
		}
	}
}

func TestParseRockspecConstantsOnlyButFlexible(t *testing.T) {
	src := `package = (not false) and "x" or "y"
version = "1.0-1"
if package == "x" then
   local extra = "readme.md"
end
dependencies = { "lua >= 5.1" }
`
	spec, err := ParseRockspec([]byte(src), "x-1.rockspec")
	if err != nil {
		t.Fatalf("constant expressions should evaluate: %v", err)
	}
	if spec.Name != "x" {
		t.Errorf("Name = %q", spec.Name)
	}
}
