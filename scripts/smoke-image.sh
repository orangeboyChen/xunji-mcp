#!/usr/bin/env bash
set -euo pipefail
origin=https://xunji.example.com
id=$(docker run -d -p 127.0.0.1::8080 \
  -e MCP_PUBLIC_ORIGIN="$origin" -e MCP_DEX_ISSUER=https://dex.example.com \
  -e MCP_DEX_CLIENT_ID=xunji-test -e MCP_DEX_CLIENT_SECRET=fixture \
  -e MCP_ALLOWED_EMAIL=owner@example.com -e XUNJI_BODY_KEY=fixture-body "$1")
trap 'docker rm -f "$id" >/dev/null' EXIT
base=http://$(docker port "$id" 8080/tcp)
curl -fsS --retry 10 --retry-delay 1 --retry-all-errors "$base/healthz"
curl -fsS "$base/.well-known/oauth-protected-resource/mcp" |
  jq -e --arg origin "$origin" '.resource == ($origin + "/mcp") and .authorization_servers == [$origin]'
curl -fsS "$base/.well-known/oauth-authorization-server" |
  jq -e '.client_id_metadata_document_supported and .code_challenge_methods_supported == ["S256"]'
test "$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$base/mcp")" = 401
test "$(curl -sS -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer fixture-body' -X POST "$base/mcp")" = 401
