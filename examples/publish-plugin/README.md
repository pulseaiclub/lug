# publish-plugin

The full life of a lug plugin, as three commands — and one command that runs
them all:

```sh
go run ./examples/publish-plugin            # the whole loop in a scratch dir
go run ./examples/publish-plugin init -dir my-plugin my-plugin
go run ./examples/publish-plugin publish -remote /tmp/my-plugin.git -tag v1.0.0 my-plugin
go run ./examples/publish-plugin consume -tag v1.0.0 -name my-plugin /tmp/my-plugin.git
```

## 1. init — the project layout

A publishable plugin is a repository with a rockspec at its root and the Lua
modules under `src/`:

```
my-plugin/
  rockspec                       name, version, dependencies, module mapping
  README.md
  src/
    my-plugin/
      init.lua                   require("my-plugin") returns this
      config.lua                 require("my-plugin.config")
```

The rockspec is what makes the repository installable:

```lua
package = "my-plugin"
version = "1.0.0-1"
dependencies = { "lug >= 0.1" }   -- e.g. also a git/url source dep
build = {
	type = "builtin",
	modules = {
		["my-plugin"] = "src/my-plugin/init.lua",
		["my-plugin.config"] = "src/my-plugin/config.lua",
	},
}
```

Anything the plugin itself needs goes into `dependencies` and resolves
automatically at install time, from the registry or from other git sources.

`lug >= 0.1` pins the interpreter itself: the request is checked against the
running lug's version (never fetched), so a plugin that needs a newer dialect
refuses to install on an older lug instead of misbehaving. Packages coming
from outside (luarocks.org) declare `lua >= x` in their rockspecs instead;
lug honors those against its 5.4 dialect, and a rockspec whose constraint
does not cover 5.4 is refused as not lug-compatible.

## 2. publish — git + tag

Push the repository with a version tag (`publish` does exactly this against
a bare repo, standing in for GitHub):

```sh
git init && git add -A && git commit -m "v1.0.0" && git tag v1.0.0
git remote add origin git@github.com:you/my-plugin.git && git push -u origin main --tags
```

The tag pins the install: consumers get exactly that snapshot.

## 3. consume — from another project

```lua
pkg.add{ url = "github:you/my-plugin", tag = "v1.0.0" }
local plugin: { greet: (string) -> string } = require("my-plugin")
print(plugin.greet("lug"))
```

One line declares it, the next uses it; dependencies resolve with it.
During development, point at your working copy instead — a local directory
clones like a repository:

```lua
pkg.add{ url = "/home/you/work/my-plugin", tag = "v1.0.0" }
```

## What counts as a lug package

Only packages written for lug install: the rockspec must declare a `lug`
dependency (`lug >= 0.1`, checked against the running lug, never fetched).
A `lua` interpreter dependency — a luarocks-style package — is refused: lug
does not run C modules or other ecosystems' native code, so those packages
would not work here anyway.
