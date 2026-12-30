# mr

Map/reduce for lug, in pure Lua on top of the coroutine library.

## Install

From a published repository:

```lua
pkg.add{ url = "github:you/mr", tag = "v1.0.0" }
local mr: { sum: ({number}) -> number } = require("mr")
print(mr.sum({1, 2, 3})) -- 6
```

`require("mr")` works on the very next line. A local checkout installs the
same way (`pkg.add{ url = "/path/to/mr", tag = "v1.0.0" }`), and during
development `src/` can go straight onto `package.path` with no install step.

## Use

```lua
type Document = { text: string }
type Counts = { [string]: number }
local mr: { job: ({ [string]: any }) -> Counts } = require("mr")
local docs: {Document} = { {text = "one two two"}, {text = "two three"} }
local counts = mr.job({ -- inferred Counts
	inputs = docs,
	map = function(doc: Document): Counts
		local out: Counts = {}
		for word: string in doc.text:gmatch("%a+") do
			out[word] = (rawget(out, word) or 0) + 1
		end
		return out
	end,
	reduce = function(key: string, values: {number}): number -- optional
		local total = 0
		for _, v: number in ipairs(values) do total = total + v end
		return total / #values
	end,
	workers = 4,                      -- cooperative map workers (default 4)
	on_progress = function(done: number, total: number): () print(done, total) end,
})

for key: string, value: number in pairs(counts) do
	print(key, value)
end
```

`mr.job(spec)` returns a table mapping every emitted key to its reduced value.

## How it works

Classic shape, three phases:

- **map** — `map(item)` runs over every input, emitting key/value pairs as a
  table. The library drives the map phase on cooperative worker coroutines:
  every worker processes exactly one input per resume and then yields, so the
  workers interleave and `on_progress(done, total)` fires between inputs.
- **shuffle** — values are grouped by key as they are emitted.
- **reduce** — `reduce(key, values)` folds a key's values into one result. The
  default ignores the key and sums the bucket.

Everything is single-threaded by construction: a lug `Env` runs one coroutine
at a time, so the shared cursor, counter and bucket table need no locking. A
worker error surfaces from `mr.job` — the message is the map's own — and the
surviving workers are closed with `coroutine.close`, so no suspended coroutine
keeps its goroutine parked.

## API

- `mr.job(spec) -> results` — run one map/reduce job. Errors if `spec.inputs`
  or `spec.map` is missing; `spec.workers` below 1 is clamped to 1.
- `mr.sum(values) -> number` — the default reduce's fold, usable on any list.
- `mr.shutdown(workers)` — close every suspended worker in the list with
  `coroutine.close` and empty it. `mr.job` calls it on a worker failure; it
  takes lists with holes and non-coroutine entries without erroring, so a
  caller can pass its live worker list directly.
