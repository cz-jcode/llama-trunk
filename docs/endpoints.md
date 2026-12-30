# Management and OpenAI endpoints

[← README](../README.md)

The [OpenAPI specification](openapi.yaml) documents the `/trunk/v1`
endpoints, including the SSE log stream and the JSON-RPC page reader.

| Path | Purpose |
| --- | --- |
| `/` | [Chat UI](chat-ui.md). Disable it with `ui.enabled: false`. |
| `/health` | Liveness probe. No client token required. |
| `/v1/*` | OpenAI-compatible API, including model listing, chat completions, embeddings, and multipart audio transcriptions. |
| `/trunk/v1/*` | Read-only management API with `status`, `topology`, `loaded`, `health`, and optional `logs`. |
| `/trunk/v1/mcp` | Authenticated MCP endpoint for [reading public web pages](chat-ui.md#web-tools-in-chat). |

For protected endpoints, send your [client API key](api-keys.md) in the
`Authorization: Bearer …` or `X-Api-Key` header.

## Logs

To expose `/trunk/v1/logs`, set `export_logs: true` in the [active topology](routing.md#configure-a-topology).
Access is limited to loopback and directly connected subnets, with token
authentication if configured.

- If the topology has a `default` backend, the router forwards log
  requests to that backend's `/admin/logs`, whether the backend was
  started by the router or separately.
- If the topology has no `default` backend and has local `exec` nodes,
  the router streams output from those processes.
- Otherwise, the router tries to relay logs from a chained gateway. Enable
  `export_logs` on each gateway along the route.