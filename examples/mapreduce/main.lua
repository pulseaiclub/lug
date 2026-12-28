-- Map/reduce over a small log corpus, using the mr package straight out of
-- its source tree. Run from the repository root with a lug host that calls
-- DoFile on this file (see README.md).
--
-- Once mr/ is pushed to GitHub the same code installs instead:
--   pkg.add{ url = "github:you/mr", tag = "v1.0.0" }
--   local mr = require("mr")
-- with no package.path work at all.

local mr_root: string = "examples/mapreduce/mr"
package.path = mr_root .. "/src/?.lua;" .. mr_root .. "/src/?/init.lua;" .. package.path
local mr = require("mr")

-- One input document.
type Doc = {
	name: string,
	text: string,
}

-- What the ranking step collects.
type WordCount = {
	word: string,
	count: number,
}

-- The corpus: six log pages whose word counts are easy to check by eye.
local docs: { Doc } = {
	{ name = "log-001", text = "the plugin loaded the plugin config and the plugin started" },
	{ name = "log-002", text = "the worker pool spawned four workers and the workers mapped the batch" },
	{ name = "log-003", text = "an error in the reducer dropped the batch the batch was retried" },
	{ name = "log-004", text = "the plugin reduced the counts and the counts were shuffled" },
	{ name = "log-005", text = "hello from the host the host handed the corpus to the script" },
	{ name = "log-006", text = "map then shuffle then reduce then map again hello hello" },
}

-- 1. Word count: the map emits one (word, count) pair per word, the shuffle
-- groups them, and the default reduce (sum) folds each word's counts.
print("word counts over " .. #docs .. " documents:")
local ok, counts = xpcall(function()
	return mr.job({
		inputs = docs,
		map = function(doc: Doc): { [string]: number }
			local out: { [string]: number } = {}
			for word: string in doc.text:gmatch("%a+") do
				local k = word:lower()
				out[k] = (out[k] or 0) + 1
			end
			return out
		end,
		workers = 4,
		on_progress = function(done: number, total: number)
			if done % 2 == 0 then
				print("  mapped " .. done .. "/" .. total)
			end
		end,
	})
end, debug.traceback)
if not ok then
	error(counts, 0)
end

-- Top words by count, ties broken alphabetically.
local ranked: { WordCount } = {}
for word: string, count: number in pairs(counts) do
	ranked[#ranked + 1] = { word = word, count = count }
end
table.sort(ranked, function(a: WordCount, b: WordCount): boolean
	if a.count ~= b.count then
		return a.count > b.count
	end
	return a.word < b.word
end)
print("top words:")
for i = 1, math.min(5, #ranked) do
	print(("  %-8s %d"):format(ranked[i].word, ranked[i].count))
end

-- 2. Reduce computes anything, not just sums: average document length per
-- document name prefix.
local lengths = mr.job({
	inputs = docs,
	map = function(doc: Doc): { [string]: number }
		return { [doc.name:match("^%a+")] = #doc.text }
	end,
	reduce = function(_, values: { number }): number
		local total: number = 0
		for _, v: number in ipairs(values) do
			total = total + v
		end
		return total / #values
	end,
	workers = 2,
})
print("average length per log:")
for prefix: string, avg: number in pairs(lengths) do
	print(("  %-6s %.1f"):format(prefix, avg))
end

print("ok")
