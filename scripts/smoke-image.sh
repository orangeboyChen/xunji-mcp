#!/usr/bin/env bash
set -euo pipefail
key=synthetic-mcp-key
id=$(docker run -d -p 127.0.0.1::8080 -e MCP_BEARER_TOKEN="$key" -e XUNJI_BODY_KEY=fixture-body "$1")
trap 'docker rm -f "$id" >/dev/null' EXIT
base=http://$(docker port "$id" 8080/tcp)
curl -fsS --retry 10 --retry-delay 1 --retry-all-errors "$base/healthz"
test "$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$base/mcp")" = 401
test "$(curl -sS -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer fixture-body' -X POST "$base/mcp")" = 401
curl -fsS "$base/mcp" -X POST \
  -H "Authorization: Bearer $key" -H 'Accept: application/json, text/event-stream' -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}' |
  jq -e '.result.serverInfo.name == "xunji-mcp"'
