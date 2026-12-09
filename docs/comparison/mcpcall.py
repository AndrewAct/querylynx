"""Call one tool on an MCP Streamable HTTP server and summarize the result.

usage: python3 -I mcpcall.py URL TOOL [NAME=VALUE ...]

Each NAME=VALUE becomes a string argument of the tool call, for example
    python3 -I mcpcall.py http://127.0.0.1:18081 validate_and_execute connection=cmp query="SELECT 1"

Prints one JSON line: elapsed seconds, whether the tool reported an error, the
number of result rows when it can tell, the response size, truncation when the
server reports it, and the start of the text. Standard library only.
"""
import json
import sys
import time
import urllib.request

PROTOCOL_VERSION = "2025-06-18"


class Session:
    def __init__(self, url):
        self.url = url
        self.session_id = None

    def post(self, message):
        """Send one JSON-RPC message; return (replies, response size in bytes)."""
        headers = {
            "Content-Type": "application/json",
            "Accept": "application/json, text/event-stream",
        }
        if self.session_id:
            headers["Mcp-Session-Id"] = self.session_id
            headers["MCP-Protocol-Version"] = PROTOCOL_VERSION

        request = urllib.request.Request(
            self.url, data=json.dumps(message).encode(), headers=headers, method="POST"
        )
        with urllib.request.urlopen(request, timeout=300) as response:
            raw = response.read().decode()
            self.session_id = response.headers.get("Mcp-Session-Id") or self.session_id

        # A server answers either with a JSON body or with an event stream.
        replies = [json.loads(line[len("data:"):]) for line in raw.splitlines() if line.startswith("data:")]
        if not replies and raw.strip():
            replies = [json.loads(raw)]
        return replies, len(raw)

    def initialize(self):
        self.post({
            "jsonrpc": "2.0",
            "id": 1,
            "method": "initialize",
            "params": {
                "protocolVersion": PROTOCOL_VERSION,
                "capabilities": {},
                "clientInfo": {"name": "compare", "version": "0"},
            },
        })
        self.post({"jsonrpc": "2.0", "method": "notifications/initialized"})

    def call_tool(self, name, arguments):
        """Return (result, response size in bytes, elapsed seconds)."""
        start = time.time()
        replies, size = self.post({
            "jsonrpc": "2.0",
            "id": 2,
            "method": "tools/call",
            "params": {"name": name, "arguments": arguments},
        })
        elapsed = time.time() - start
        return replies[-1].get("result") or {}, size, elapsed


def count_json_values(text):
    """Count rows in Toolbox's text output: a JSON list, or JSON objects back to back."""
    try:
        parsed = json.loads(text)
        return len(parsed) if isinstance(parsed, list) else 1
    except ValueError:
        pass

    decoder = json.JSONDecoder()
    count, i = 0, 0
    while i < len(text):
        _, i = decoder.raw_decode(text, i)
        count += 1
        while i < len(text) and text[i] in " \n,":
            i += 1
    return count


def summarize(result, size, elapsed):
    texts = [c.get("text", "") for c in result.get("content", []) if c.get("type") == "text"]
    summary = {
        "elapsed_s": round(elapsed, 2),
        "is_error": bool(result.get("isError")),
        "response_bytes": size,
    }

    structured = result.get("structuredContent") or {}
    if "result" in structured:
        # QueryLynx: rows and the truncation flag are structured.
        summary["rows"] = len(structured["result"].get("Rows") or [])
        summary["truncated"] = structured["result"].get("Truncated", False)
    elif not summary["is_error"]:
        # Toolbox: rows are JSON inside the text content.
        summary["rows"] = sum(count_json_values(text) for text in texts)

    summary["text_start"] = "".join(texts)[:140]
    return summary


def main():
    url, tool = sys.argv[1], sys.argv[2]
    arguments = dict(pair.split("=", 1) for pair in sys.argv[3:])

    session = Session(url)
    session.initialize()
    print(json.dumps(summarize(*session.call_tool(tool, arguments))))


if __name__ == "__main__":
    main()
