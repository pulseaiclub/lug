-- The http library, driven against the local server the Go host started
-- (base_url is an ordinary global set before this script runs).

-- The response is a table: status, status_text, headers, body. Header names
-- are looked up case-insensitively.
type Response = {
	status: number,
	status_text: string,
	headers: { [string]: string },
	body: string,
}

-- A streaming response (http.open) adds methods. Each takes self, so they
-- are called with a colon: stream:sse(), stream:close().
type Stream = {
	status: number,
	status_text: string,
	headers: { [string]: string },
	body: string,
	read: (self: Stream, n: number?) -> string,
	lines: (self: Stream) -> (() -> string),
	sse: (self: Stream) -> (() -> Event),
	close: (self: Stream) -> (),
}

-- One Server-Sent Event: an unnamed event is "message", id is optional.
type Event = {
	event: string,
	data: string,
	id: string?,
}

-- 1. A buffered GET: http.request reads the whole body before it returns.
local res: Response = http.request{ url = base_url .. "/hello" }
print("status:", res.status, res.status_text)
local hello = json.decode(res.body)
print("hello:", hello.message, res.headers["Content-Type"])

-- 2. A POST with a JSON body: options.json encodes the table, adds
-- content-type: application/json, and implies method POST. A status above 299
-- would be a response, not an error -- only transport failures raise.
res = http.request{
  url = base_url .. "/echo",
  json = { name = "lug", tags = { "fast", "small" } },
}
local echo = json.decode(res.body)
print("echo:", echo.name, echo.tags[1], echo.tags[2])

-- 3. Server-Sent Events in one call: http.sse opens the stream, checks the
-- status and content type, and calls on_event for every event. Returning
-- false stops the stream early.
http.sse({ url = base_url .. "/events" }, function(event: Event): boolean
  local text = event.data:gsub("\n", " ") -- multi-line data joins with \n
  print("sse:", event.event, text)
  return event.event ~= "done"
end)

-- 4. The same stream by hand: http.open returns before the body is read, so
-- the script decides how to consume it. Here we leave early, which is why the
-- connection must be closed explicitly.
local stream: Stream = http.open{ url = base_url .. "/events" }
print("stream:", stream.status)
for event: Event in stream:sse() do
  if event.event == "count" then
    local text = event.data:gsub("\n", " ")
    print("stream:", text)
    break
  end
end
stream:close()
print("done")
