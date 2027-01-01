# Routing and topology

[← README](../README.md)

The [routing diagram in the README](../README.md#routing) shows how model
IDs flow from a client through entry and chained gateways. This guide covers
the configuration behind it.

The router returns HTTP 400 if the node prefix is unknown or if a client
sends a bare model ID and no home backend is configured.

`GET /v1/models` lists the IDs clients should use. The router fetches and
caches catalogs concurrently and skips unreachable nodes. Catalog and
topology discovery stop at a depth of six.

## Real-world example: OpenCode agents in a homelab

In this OpenCode session, the Architect is the primary agent. It delegates
tasks to the Coder and Reviewer subagents (dotted arrows). All three send
model requests through the same llama-trunk endpoint.

```mermaid
flowchart TD
    accTitle: One OpenCode session across three backends
    accDescr: OpenCode runs an architect and two subagents. The architect uses the default backend, the coder uses Mistral on the M5 Pro, and the reviewer uses Qwen4 on the RTX 3080.

    opencode["OpenCode"] --> design(["Architect · Primary agent"])
    design -.-> coding(["Coder · Subagent"])
    design -.-> reviewing(["Reviewer · Subagent"])
    design -->|"architect"| trunk["llama-trunk"]
    coding -->|"m5pro/coder"| trunk
    reviewing -->|"rtx3080/reviewer"| trunk
    trunk --> home["default<br/>Codex adapter"]
    trunk --> mac["M5 Pro<br/>llama-switch (Mistral)"]
    trunk --> gpu["RTX 3080<br/>llama-switch (Qwen4)"]

    classDef gateway stroke:#3b82f6,stroke-width:2px
    class trunk gateway
```

The model names and aliases are illustrative. In this example, the
OpenAI-compatible Codex adapter accepts `architect` unchanged. The two
llama-switch instances receive `coder` and `reviewer` respectively and
load the corresponding models on demand. You can also use llama-switch
as the default backend.

## Configure a topology

A topology defines the backends a router can reach. Set `TOPOLOGY` to pick
one from your configuration. It defaults to `main`. If the selected name
is missing, the router uses the only configured topology or reports a
startup error when there are several. You can share a config across
machines and select a different topology on each.

- **`default`** is an optional home backend. Omit it if all models are
  served by named nodes.
- **`nodes`** is an optional list of named upstreams. Each can point to
  an OpenAI-compatible server or another gateway.
- **`export_logs`** enables [log streaming](endpoints.md#logs) for the
  selected topology and defaults to `false`.

Configure at least one backend in `default` or `nodes` before starting the router.
On a trusted LAN, you can also [discover and pair routers](discovery.md)
instead of adding named nodes manually.

### Backend selection

Set `url` to the backend or proxy base URL. Include `exec` only when
the router should start and supervise the process. Restart the router
after changing the configuration.

| Configuration | Behavior |
| --- | --- |
| `enabled: false` | Skip the backend entirely. |
| Enabled with `exec` | Start the process and forward requests to `url`. |
| Enabled without `exec` | Connect to the existing service at `url`. |

These rules apply to both `default` and named nodes. Omitting `enabled`
is equivalent to `enabled: true`. At least one backend must remain enabled.

### Node parameters

These settings apply both to `default` and to each entry under `nodes`.

| Parameter | Required? | Default | What it does |
| --- | --- | --- | --- |
| `enabled` | No | `true` | Set to `false` to skip this backend during startup, including validation, process supervision, catalog requests and routing. |
| `url` | When enabled | | Base URL of the backend, starting with `http://` or `https://`. The router appends API paths such as `/v1/models`. |
| `piper_path` | No | Unset | Translate speech requests for a native Piper server at `/synthesize` or `/`. Omit for OpenAI-compatible servers such as Supertonic. |
| `name` | Yes under `nodes`. Optional for `default`. | Unset | Under `nodes`, this becomes the model ID prefix. Names in the list must be unique and cannot contain `/`. On `default`, it only labels the backend. |
| `api_key` | No | Unset | Token sent to this backend as `Authorization: Bearer …`. An empty value sends no token. |
| `exec` | No | Unset | Starts a local backend process and stops its process tree when the router shuts down. Use an argument list to launch directly, or a string to run through `sh -c` on Unix or `cmd.exe` on Windows. When omitted, the router connects to an already running backend. |
| `retries` | No | `0` | Number of times to restart an `exec` process after it exits. With `0`, it runs once. |
| `ca_file` | No | Unset | Path to a PEM file containing trusted CA certificates. Adds those certificates to the system roots used to verify this HTTPS backend. The router validates the file at startup. |
| `insecure` | No | `false` | Set to `true` to skip HTTPS certificate and hostname verification for this backend. |
| `cache_seconds` | No | `5` | How long to reuse a fetched model catalog. Set to `0` to use the default. |
| `timeout_seconds` | No | `5` | Time limit for fetching the catalog, including any follow-up probe to identify the backend type. Set to `0` to use the default. |

On Linux, if the router crashes or receives `SIGKILL`, the kernel kills
each direct `exec` child. Use an argument list to start the backend directly.
If you need a shell script, use `exec` for its final command so the backend
replaces the shell. Separate grandchildren can survive a forced shutdown.

For plain HTTP or HTTPS with a certificate trusted by the system, omit
`ca_file` and `insecure`. For HTTPS with a private CA, set
`ca_file: .tls/backend-ca.pem` and leave `insecure` at its default.
If you set both, `insecure: true` skips verification at runtime and
the router still validates the CA file at startup.

Use `$VAR` or `${VAR}` for token values and set them in the environment.
[Server API keys](api-keys.md) authorize clients. The router uses each node's own
`api_key` for requests to that node. `config.yaml` is ignored by Git.
If you already use a separate launcher for your home backend, `start.sh`
accepts its command through `SWITCH_START`.

### Example: One entry point for two gateways

The [routing diagram](../README.md#routing) uses two llama-trunk instances.
Replace the `topologies` section in the [quick start](../README.md#quick-start)
with the following on both machines. Use hostnames that resolve on your
network. On the GPU machine, listen on an address the main gateway can reach
and configure HTTPS with a trusted certificate.

```yaml
topologies:
  main:
    default:
      url: http://127.0.0.1:8080
    nodes:
      - name: rtx3080
        url: https://gpu.lan:18080
        api_key: $GPU_TRUNK_TOKEN
      - name: m5pro
        url: https://m5pro.lan:8080
  rtx3080:
    nodes:
      - name: speech
        url: http://127.0.0.1:8090
```

Run `TOPOLOGY=main ./bin/llama-trunk serve config.yaml` on the entry machine
and `TOPOLOGY=rtx3080 ./bin/llama-trunk serve config.yaml` on the GPU
machine. If both use `server.api_key: $LLAMA_TRUNK_TOKEN`, set that variable
independently on each machine. On the entry machine, set `GPU_TRUNK_TOKEN`
to the value of `LLAMA_TRUNK_TOKEN` on the GPU machine.

| Model ID sent to the entry gateway | Model ID sent to the next hop | Model ID received by the inference backend |
| --- | --- | --- |
| `llama` | `llama` → home backend | `llama` |
| `m5pro/embed` | `embed` → `m5pro` | `embed` |
| `rtx3080/speech/whisper` | `speech/whisper` → `rtx3080` | `whisper` → `speech` |

Use `GET /trunk/v1/topology` to inspect the discovered tree and
`GET /v1/models` to confirm the model IDs available to clients.
