# Lua modules

This directory contains a pure Lua example of loading modules with `require`.

Run `main.lua` from the repository root in a host that embeds lug and calls
`lug.DoFile(env, "examples/module/main.lua")`.

The script uses lug's default `package.path` (`./?.lua;./?/init.lua`) from the
repository root, then loads:

- `examples.module.modules.mathx` from `examples/module/modules/mathx.lua`
- `examples.module.lib.text` from `examples/module/lib/text.lua`

Each module returns a table. `require` returns and caches that table in
`package.loaded` for the current environment.
