// Command types prints the type errors of an annotated script without
// running it, which is what a host with an editor plugin or a build step
// would do. The default compiler uses the same analysis as a mandatory gate;
// this example shows how to inspect diagnostics without executing the script.
package main

import (
	"fmt"
	"os"

	"github.com/pulseaiclub/lug"
)

const src = `
-- Annotated code is checked: parameters, returns, fields and calls.
type Point = { x: number, y: number }

local function dist(a: Point, b: Point): number
	local dx = a.x - b.x
	local dy = a.y - b.y
	return math.sqrt(dx * dx + dy * dy)
end

local origin: Point = { x = 0, y = 0 }
print(dist(origin, { x = 3, y = "4" }))

-- Locals initialized with a number keep that type without an annotation.
local count = 1
count = "two"

-- Unspecified host globals remain dynamic.
local anything = unknownLibrary.value()
anything:whatever(anything)
`

func main() {
	errs, err := lug.CheckString(src, "types.lua")
	if err != nil {
		fmt.Println("parse error:", err)
		os.Exit(1)
	}
	for _, e := range errs {
		fmt.Printf("types.lua:%d: %s\n", e.Line, e.Msg)
	}
	if len(errs) == 0 {
		fmt.Println("no type errors")
	}
}
