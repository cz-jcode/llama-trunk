# llama-trunk

[![CI](https://github.com/cz-jcode/llama-trunk/actions/workflows/ci.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/ci.yml)
[![CodeQL](https://github.com/cz-jcode/llama-trunk/actions/workflows/codeql.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/codeql.yml)
[![Dependency licenses](https://github.com/cz-jcode/llama-trunk/actions/workflows/dependency-licenses.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/dependency-licenses.yml)
[![Dependabot](https://img.shields.io/badge/dependabot-active-blue?logo=dependabot)](https://github.com/cz-jcode/llama-trunk/network/updates)
[![Release](https://img.shields.io/github/v/release/cz-jcode/llama-trunk)](https://github.com/cz-jcode/llama-trunk/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

A lightweight, thin OpenAI-compatible **router front**. It owns the public
surface — HTTPS, one client token, CORS, and an optional chat UI — and routes
inference to **nodes**. It holds no model lifecycle: loading/unloading models,
VRAM budgeting and switching stay in the home backend (the switch), never here.

The router does not care what runs behind it. Every node is just an OpenAI v1
endpoint; the home node is whatever switch you point it at (llama-switch
today) and can be swapped without touching the router.

## You can chain

Nodes chain. A topology's `default` is the **home** backend (the local switch);
`nodes` are **upstream** nodes — other gateways or plain v1 servers. An upstream
may itself be a gateway that chains further, so the tree grows:

```
client → llama-trunk ─┬─ default (home switch)
                      ├─ rtx3080 (gateway) ── its own upstreams …
                      └─ m5pro  (plain v1)
```

Models are namespaced `<node>/<model>`, so a chain stays unambiguous and each
hop strips one prefix. Chains are depth-bounded (`X-Upstream-Depth`, cap 6) so
a cycle cannot recurse forever. Nodes are auto-detected as a **gateway**
(answers `/v1/topology`) or a **plain v1** server; both proxy the same way.

## Topologies

A config holds one or more **topologies**; a process picks one with `$TOPOLOGY`
(default `main`). You can share one config across machines (each picks its
topology) or keep per-machine configs — either works. A topology has an
optional `default` home backend (its models are served **bare** — "here") plus
`nodes`: chained upstreams whose models are namespaced `<name>/<model>`:

```yaml
topologies:
  main:
    default: {url: http://127.0.0.1:8080, api_key: $SWITCH_TOKEN}
    nodes:
      - {name: rtx3080, url: https://192.168.68.81:18080, api_key: $…, insecure: true}
      - {name: m5pro,   url: http://192.168.68.92:8080,   api_key: $…, exec: /path/to/indexer}
  rtx3080:
    default: {url: http://127.0.0.1:8080, api_key: $SWITCH_TOKEN}
```

`default` is explicit and optional ("if it exists" — omit it for a pure relay),
and because its models are bare, `default` never nests inside a chain. Any node
may carry an `exec` — the executable (binary or script) that runs it. The router
spawns it at start, relays its output to the log, and kills the whole tree on
shutdown; a node without `exec` is a remote server reached by `url` only. Give
`exec` as a string (run via `sh -c`, shell parses args) or as an argv list
(exec'd directly, no shell). This is process supervision, not model lifecycle —
load/unload stays in the backend.

## Layout

| Path | What it is |
| --- | --- |
| `/` | chat UI (toggle with `ui.enabled`) |
| `/chat/vendor/*` | chat UI assets (pdf.js) |
| `/v1/*` | OpenAI-compatible inference (`/v1/models`, `/v1/chat/completions`, …) |
| `/trunk/v1/*` | llama-trunk REST API (read-only): `status`, `topology`, `loaded`, `logs` (opt-in), `health` |
| `/health` | liveness (no auth) |

`/v1` stays pure OpenAI. Management lives under the versioned `/trunk/v1`.

Set `export_logs: true` in the active topology to expose `/trunk/v1/logs`.
The endpoint is off by default. When enabled, it accepts loopback and directly
connected subnet peers and requires the client token if configured. Enable it
on each trunk in the path when relaying logs through chained trunks.

## Routing

- A **bare** id goes to the home backend (`default`); its models are listed bare.
- `<node>/<model>` goes to that node, prefix stripped per hop.
- A bare id with no `default`, or an unknown node → 400.
- Catalogs are fetched concurrently. An unreachable node contributes no
  models, and its timeout runs alongside the other fetches.

## Build & run

```bash
make build                 # → bin/llama-trunk
cp config.example.yaml config.yaml   # edit: token, nodes per profile
export LLAMA_TRUNK_TOKEN=… SWITCH_TOKEN=… CHILD_GATEWAY_…_TOKEN=…
TOPOLOGY=main ./start.sh   # runs the router for that topology; SWITCH_START also starts the switch
```

`start.sh` is the shared launcher: it runs `llama-trunk` and, if `SWITCH_START`
is set, the home switch alongside (killed together). See `go.mod` for the
minimum Go version used by CI.

### Platforms

Releases cover **linux** and **darwin**, `amd64` and `arm64` (CGO disabled,
single static binary). **Windows is not supported**: supervision uses Unix
process groups (`Setpgid` + group kill) and `SIGTERM`/`SIGKILL`, and memory
reporting reads `/proc`; none of these compile or behave on Windows. A port
would need build tags (per-OS supervise + memory), not just a build target.

## TLS for nodes

- `insecure: true` — skip certificate verification (self-signed LAN nodes).
- `ca_file: <path>` — verify against system roots **plus** a PEM bundle (a
  private CA). Bad paths fail validation at startup.
- `http://` needs neither.

## Configuration

`config.yaml` is gitignored; only `config.example.yaml` is tracked. The schema
is `config.schema.json`. Every node's `api_key`, the server `api_key` and any
`$VAR` value are expanded from the environment, never stored in the file.

## License

MIT, © cz.jcode. Includes code derived from llama-switch (© Sukarn, MIT) —
see `NOTICE`.
