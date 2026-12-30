# map/reduce

`mr/` is a complete publishable lug package — a rockspec, a README and one
module under `src/` — and `main.lua` drives it over a small log corpus.

Run `main.lua` from the repository root in a host that embeds lug and calls
`lug.DoFile(env, "examples/mapreduce/main.lua")`:

```
word counts over 6 documents:
  mapped 2/6
  mapped 4/6
  mapped 6/6
top words:
  the      16
  plugin   4
  and      3
  batch    3
  hello    3
average length per log:
  log    60.5
ok
```

## The package

```
mr/
  rockspec            name, version, lug pin, module mapping
  README.md           the package's own docs
  src/
    mr/
      init.lua        require("mr")
```

`main.lua` puts `mr/src` on `package.path` and requires it straight from the
source tree. Publish `mr/` to GitHub (`git tag v1.0.0 && git push --tags`) and
the same code installs instead:

```lua
pkg.add{ url = "github:you/mr", tag = "v1.0.0" }
local mr: { sum: ({number}) -> number } = require("mr")
local total = mr.sum({1, 2, 3}) -- inferred number
```

with no `package.path` work; a local checkout installs the same way
(`pkg.add{ url = "/path/to/mr", tag = "v1.0.0" }`). See `mr/README.md` for the
API and `examples/publish-plugin` for the publishing side.

## What `main.lua` covers

1. **Word count** — `map(doc)` emits one count per word, the shuffle groups
   them, the default reduce sums each word's bucket, and the top five words
   print by count with ties broken alphabetically. `on_progress(done, total)`
   fires between inputs.
2. **Custom reduce** — the map emits a document length keyed by the document
   name's alphabetic prefix and `reduce(key, values)` returns the average, so
   a job's reduce is not limited to sums.

Worker errors propagate out of `mr.job` with the surviving workers closed, so
the job fails without leaving suspended coroutines behind. Everything is
single-threaded by construction: a lug `Env` runs one coroutine at a time.
