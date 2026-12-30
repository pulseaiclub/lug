-- Run from the repository root with a lug host that calls DoFile on this file.
-- The default package.path is ./?.lua;./?/init.lua, so these module files
-- resolve from the repository root without changing package.path.
-- Each module is checked separately. State the interface at the require boundary.
type Binary = (number, number) -> number
type MathX = { add: Binary, mul: Binary }
local mathx: MathX = require("examples.module.modules.mathx")
print("mathx.add(3, 4) =", mathx.add(3, 4))
print("mathx.mul(2, 5) =", mathx.mul(2, 5))

-- require caches a module's first return value in package.loaded.
local cached: MathX = require("examples.module.modules.mathx")
print("cached module =", cached == mathx)

local text: { shout: (string) -> string } = require("examples.module.lib.text")
print(text.shout("hello from a module"))
