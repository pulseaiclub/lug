-- Run from the repository root with a lug host that calls DoFile on this file.
-- The default package.path is ./?.lua;./?/init.lua, so these module files
-- resolve from the repository root without changing package.path.
local mathx = require("examples.module.modules.mathx")
print("mathx.add(3, 4) =", mathx.add(3, 4))
print("mathx.mul(2, 5) =", mathx.mul(2, 5))

-- require caches a module's first return value in package.loaded.
local cached = require("examples.module.modules.mathx")
print("cached module =", cached == mathx)

local text = require("examples.module.lib.text")
print(text.shout("hello from a module"))
