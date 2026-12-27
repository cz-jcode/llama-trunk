# AGENTS.md — llama-trunk

Guidance for AI coding agents working in this repo.

## What this is

`llama-trunk` is a **thin OpenAI-compatible router front**: one Go binary with
no subpackages. It owns the public
surface (HTTPS, one client token, CORS, chat UI) and routes inference to a
**local backend** (the model switch) and **chained upstreams**. It holds **no
model lifecycle** — load/unload, VRAM, switching stay in the local backend.
The router is backend-agnostic: whatever speaks OpenAI v1 can be the local
backend.

## Layout

| Path | Responsibility |
| --- | --- |
| `src/main.go` | CLI (`serve [config]`), config path resolution, graceful shutdown. |
| `src/config.go` | `Config`/`ServerConfig`/`UIConfig`/`Topology`/`UpstreamConfig`, loading, `$TOPOLOGY` resolution, `$VAR` secret expansion, defaults, `Validate`. |
| `src/proxy.go` | `ProxyServer` — routing (`/`, `/chat`, `/v1`, `/trunk/v1`), chat UI serving, catalog merge, inference proxy, trunk REST handlers. |
| `src/page_mcp.go`, `src/page_reader.go`, `src/page_markdown.go` | Read-only MCP endpoint for public pages, outbound network checks, and HTML-to-Markdown extraction. |
| `src/upstream.go` | `UpstreamManager` — node catalog fetch + cache, gateway/v1 auto-detect, TLS clients (insecure / `ca_file`), topology, request forwarding. |
| `src/security.go` | CORS, single-token auth, CSRF origin check, forward-path allow-list, upstream request prep. |
| `src/jsonscan.go` | `scanRequest` — fast one-pass model/stream extraction. |
| `src/logger.go` | stdout logging (router diagnostics). Model logs are relayed from the switch via `/trunk/v1/logs` → its `/admin/logs`; the router keeps no log ring. |
| `src/supervise.go` | `Supervisor` — spawns each node's `exec` at start (own process group, output relayed to the log + a bounded ring for `/trunk/v1/logs`), restarts it up to `retries` after a crash, kills the tree on shutdown. Process lifecycle only. |
| `config.example.yaml` | the only tracked config; `config.yaml` is gitignored. |
| `config.schema.json` | JSON Schema for the config. |
| `chat/chat.html`, `chat/assets/` | the toggleable chat UI. |
| `start.sh` | shared launcher: router + (optional) local switch. |

## Conventions

- **Single package in `src/`.** No subpackages; one file per concern.
- **Go 1.26** (see `go.mod` for the patch version). Use the standard library,
  YAML v3 for configuration, and `golang.org/x/net/html` for parsing public web pages.
  Add dependencies only when needed.
- **All English**: code, comments, README, config, commit messages.
- **No *model* lifecycle in the router.** Never add load/unload/VRAM logic
  here; the router forwards to the local backend, which owns model lifecycle.
  Do not recombine router and switch. (Process supervision of `exec` nodes is
  the one exception — `supervise.go` spawns/kills processes, never models.)
- **Ultra simple.** One client token, no budget logic. A topology is `default` +
  `nodes` (`$TOPOLOGY`); resist adding features that belong in the home
  backend. Nodes chain — keep the prefix/depth rules intact. An `exec` on any
  node is spawned by the router (process tree, killed on shutdown); a node
  without `exec` is remote (url only).
- **`/v1` stays pure OpenAI.** Management endpoints live under `/trunk/v1`
  (versioned, separate location). Keep the split.
- **Derived code is MIT (llama-switch, © Sukarn).** `NOTICE` preserves the
  attribution; keep it when copying code in or out.

## Routing model

- `$TOPOLOGY` (default `main`) picks the topology. A topology has an optional
  `default` home backend (its models are served **bare**, and it is the logs
  source) plus `nodes`: chained upstreams whose models are `<name>/<model>`.
- A bare id → `default`; `<node>/<model>` → that node, prefix stripped per hop
  (`resolveNode`). Nodes **chain**: a gateway node may chain further;
  depth-bounded (`X-Upstream-Depth`, cap 6).
- `default` is explicit and optional; because its models are bare, `default`
  never nests inside a chain. Any node may carry an `exec` (binary or script)
  that the router spawns and tree-kills; without it the node is remote (url).
- Unreachable nodes contribute nothing and never block the catalog.
- Nodes auto-detect as gateway (`/v1/topology`) or plain v1; both proxy
  identically. A plain v1 node's missing endpoints 404 through — expected.

## Build & test

```bash
make build   # bin/llama-trunk
make test    # go test ./src
make vet
```

Install the Go version required by `go.mod` and make `go` available on `PATH`.
Run from the repo root so relative `ui.html`/`ui.assets` and `.tls/` resolve.

## Smoke

Start with a fake local backend + upstream (plain HTTP), then check: `/health`
(open), `/v1/models` (token, merged catalog with `via`/`kind`), `/v1/chat/
completions` forward, `/trunk/v1/status` (setup identity), `/trunk/v1/topology`
(v1 nodes as kind, not error), `ui.enabled: false` drops `/`. See the test
suite for the exact expectations.
