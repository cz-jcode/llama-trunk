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

## Speech synthesis

`POST /v1/audio/speech` routes an OpenAI speech request by the JSON
`model` field. A node with `piper_path` set accepts the model `default`
after prefix removal and returns WAV. For example, send
`{"model":"piper/default","input":"Hello","voice":"default","response_format":"wav"}`.
The router sends only the text and optional voice to the configured native
Piper path. See [spoken chat](chat-ui.md#spoken-chat-via-trunk).

## Realtime WebSocket

Connect to `wss://router.example/v1/realtime?model=studio%2Fvoice`
with the same client authorization header as other inference requests.
Use `ws://` for local HTTP testing. The initial HTTP/1.1 GET must request a
WebSocket upgrade. Reverse proxies in front of the router must support it.
If you override `server.forward_paths`, include `/v1/realtime` on each hop.

The `model` query parameter selects the route. In the example, the
`studio` node receives `model=voice`. Bare names use the default backend.
Each router strips one prefix, applies its node credentials and increments
the chain depth. Only the model query parameter is passed upstream. After
the upgrade, both sides exchange WebSocket frames directly through the
tunnel. The router does not rewrite models in events or convert protocols.

The [built-in voice client](chat-ui.md#live-voice) sends the client key
in a WebSocket subprotocol because browser code cannot set Authorization.
Use HTTPS and avoid logging `Sec-WebSocket-Protocol` headers. The router
checks the browser origin and consumes the credential before forwarding.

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