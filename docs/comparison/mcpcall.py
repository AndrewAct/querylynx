"""Minimal MCP Streamable HTTP client for the comparison script (stdlib only).

usage: python3 -I mcpcall.py URL TOOL JSON_ARGS
Initializes a session, calls one tool, and prints one JSON line: elapsed seconds,
isError, the number of result rows when it can tell, response bytes, truncation
when reported, and the start of the text.
"""
import json
import sys
import time
import urllib.request

url, tool, args = sys.argv[1], sys.argv[2], json.loads(sys.argv[3])
HEADERS = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}


def post(body, sid=None):
    headers = dict(HEADERS)
    if sid:
        headers["Mcp-Session-Id"] = sid
        headers["MCP-Protocol-Version"] = "2025-06-18"
    req = urllib.request.Request(url, data=json.dumps(body).encode(), headers=headers, method="POST")
    with urllib.request.urlopen(req, timeout=300) as resp:
        raw = resp.read().decode()
        sid = resp.headers.get("Mcp-Session-Id") or sid
    msgs = [json.loads(line[5:]) for line in raw.splitlines() if line.startswith("data:")]
    if not msgs and raw.strip():
        msgs = [json.loads(raw)]
    return msgs, sid, len(raw)


_, sid, _ = post({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {
    "protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "compare", "version": "0"}}})
post({"jsonrpc": "2.0", "method": "notifications/initialized"}, sid)

start = time.time()
msgs, _, size = post({"jsonrpc": "2.0", "id": 2, "method": "tools/call",
                      "params": {"name": tool, "arguments": args}}, sid)
elapsed = time.time() - start
res = msgs[-1].get("result") or {}
texts = [c.get("text", "") for c in res.get("content", []) if c.get("type") == "text"]
out = {"elapsed_s": round(elapsed, 2), "is_error": bool(res.get("isError")), "response_bytes": size}

structured = res.get("structuredContent") or {}
if "result" in structured:  # QueryLynx validate_and_execute
    out["rows"] = len(structured["result"].get("Rows") or [])
    out["truncated"] = structured["result"].get("Truncated", False)
elif not out["is_error"]:  # Toolbox: rows as JSON in the text content
    rows = 0
    for text in texts:
        try:
            parsed = json.loads(text)
            rows += len(parsed) if isinstance(parsed, list) else 1
        except ValueError:
            dec, i = json.JSONDecoder(), 0
            while i < len(text):
                _, i = dec.raw_decode(text, i)
                rows += 1
                while i < len(text) and text[i] in " \n,":
                    i += 1
    out["rows"] = rows
out["text_start"] = "".join(texts)[:140]
print(json.dumps(out))
