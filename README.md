# <img src="chat/assets/logo.svg" width="40" height="40" alt=""> llama-trunk

[![CI](https://github.com/cz-jcode/llama-trunk/actions/workflows/ci.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/ci.yml)
[![CodeQL](https://github.com/cz-jcode/llama-trunk/actions/workflows/codeql.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/codeql.yml)
[![Codacy grade](https://app.codacy.com/project/badge/Grade/dbe4f50956e44526aeb1167e957c1c1d)](https://app.codacy.com/gh/cz-jcode/llama-trunk/)
[![Dependency licenses](https://github.com/cz-jcode/llama-trunk/actions/workflows/dependency-licenses.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/dependency-licenses.yml)
[![Dependabot](https://img.shields.io/badge/dependabot-active-blue?logo=dependabot)](https://github.com/cz-jcode/llama-trunk/network/updates)
[![Release](https://img.shields.io/github/v/release/cz-jcode/llama-trunk)](https://github.com/cz-jcode/llama-trunk/releases)

llama-trunk brings models from multiple machines together behind **one
OpenAI-compatible endpoint and one model list**.

![llama-trunk routes bare model IDs to the home backend, m5pro/embed to a Mac Studio, and rtx3080/speech/whisper through a second gateway to a GPU server.](docs/routing-overview.png)

## Why llama-trunk?

I built llama-trunk because I have several machines at home and wanted to
use them together. I run different [OpenCode](https://opencode.ai/)
configurations, each with its own mix of agents and models.

I use [llama-switch](https://github.com/sukarn-m/llama-switch) to load
and unload models on demand on each machine.
With llama-trunk, all my agents share one endpoint. I can change which
machine an agent uses by changing its model ID in OpenCode.

I built llama-trunk to complement these tools, not to replace them.
You can keep using [Open WebUI](https://github.com/open-webui/open-webui)
as your chat client and connect [LiteLLM](https://github.com/BerriAI/litellm)
or any other OpenAI-compatible backend alongside llama-switch.

For my homelab, a single Go binary and a YAML file are enough for routing.
The optional [built-in chat](docs/chat-ui.md) runs without a separate
service or server-side database. The router and browser UI require neither
Python nor Docker. The optional [local voice services](docs/voice.md) use Python.

## Features

- **[Single static binary](https://github.com/cz-jcode/llama-trunk/releases):** one native executable for Linux, macOS, and Windows on amd64 and arm64, with no runtime dependencies.
- **[Prefix-based routing & chaining](docs/routing.md):** route model requests across hosts (e.g. `m5pro/embed`, `rtx3080/speech/whisper`).
- **[LAN discovery and pairing](docs/discovery.md):** find nearby routers and add them to the active topology with `pair nodes`.
- **[Process supervision](docs/routing.md#node-parameters):** the router starts local services for enabled nodes, logs their output, and stops their process trees on shutdown.
- **TLS and access control:** configure [TLS and CORS](config.example.yaml), [client API keys](docs/api-keys.md), and [per-node bearer tokens and CA bundles](docs/routing.md#node-parameters).
- **[Built-in chat](docs/chat-ui.md):** streaming chat with web tools, attachments, and a request inspector. Spoken chat, live voice, and per-message read-aloud are **beta**.

## Routing

Clients send a model ID to the entry gateway. The arrows from each gateway
show the ID it forwards to the next server.

```mermaid
flowchart TD
    accTitle: Model routing through two llama-trunk gateways
    accDescr: Bare model IDs go to the home backend. Named nodes receive the model ID with their prefix removed. The rtx3080 gateway removes a second prefix before forwarding to speech.

    client(["API client or chat UI"])
    entry["Entry gateway (llama-trunk)"]
    home["default (home backend)"]
    metal["m5pro (embeddings backend)"]
    gpu["rtx3080 (llama-trunk)"]
    speech["speech (transcription backend)"]

    client -->|"Requested model ID"| entry
    entry -->|"llama"| home
    entry -->|"embed"| metal
    entry -->|"speech/whisper"| gpu
    gpu -->|"whisper"| speech

    classDef gateway stroke:#3b82f6,stroke-width:2px
    class entry,gpu gateway
```

- **Home backend.** Send `llama` to route it unchanged to `default`.
- **Named backend.** Send `m5pro/embed` to route `embed` to `m5pro`.
- **Chained gateways.** Send `rtx3080/speech/whisper`. The entry gateway
  sends `speech/whisper` to `rtx3080`, which sends `whisper` to `speech`.

An unknown node prefix or a bare model ID without a home backend returns
HTTP 400; `GET /v1/models` lists the IDs clients should use. Configure
backends and chaining in [Routing and topology](docs/routing.md).

## Quick start

Start an OpenAI-compatible backend at `http://127.0.0.1:8080`.

### Build from source

Install Git, Bash, Make, and Go 1.26.12 or newer. Put Go on `PATH`.
See [go.mod](go.mod) for the minimum version.

Run the following script in Bash to clone, configure, build, and start the
router. Replace the client token before running it. If your backend requires a
token, add `api_key: $SWITCH_TOKEN` under `default` in the YAML below and export
`SWITCH_TOKEN` before running the script.

```bash
export LLAMA_TRUNK_TOKEN='replace-with-your-own-token'

git clone https://github.com/cz-jcode/llama-trunk.git &&
cd llama-trunk &&
cat > config.yaml <<'YAML' &&
server:
  host: 127.0.0.1
  port: 18080
  api_key: $LLAMA_TRUNK_TOKEN
  cors_allow_origins:
    - http://127.0.0.1:18080

ui:
  html: chat/chat.html
  assets: chat/assets

topologies:
  main:
    default:
      url: http://127.0.0.1:8080
YAML

make build &&
./bin/llama-trunk serve config.yaml
```

Open [the chat UI](http://127.0.0.1:18080/) or list the available models from
another terminal. Export the same `LLAMA_TRUNK_TOKEN` there first.

```bash
curl -H "Authorization: Bearer $LLAMA_TRUNK_TOKEN" http://127.0.0.1:18080/v1/models
```

This example listens on loopback. For HTTPS, set both `server.tls_cert` and
`server.tls_key`. See [the full example](config.example.yaml) and
[configuration schema](config.schema.json) for the available settings.

### Use a release archive on Linux or macOS

Download and extract the archive for your platform from
[Releases](https://github.com/cz-jcode/llama-trunk/releases). Save the YAML
from the [source build example](#build-from-source) as `config.yaml` alongside
the executable. If your backend requires a token, add `api_key: $SWITCH_TOKEN`
under `default` and export `SWITCH_TOKEN` before starting the router.
Run these commands from the extracted directory so the chat paths resolve.

```bash
export LLAMA_TRUNK_TOKEN='replace-with-your-own-token'
./llama-trunk serve config.yaml
```

Open [the chat UI](http://127.0.0.1:18080/) or use the model-listing command above.

### Windows

Extract the [Windows release ZIP](https://github.com/cz-jcode/llama-trunk/releases), or clone the repository and build from
PowerShell with Go on `PATH`.

```powershell
git clone https://github.com/cz-jcode/llama-trunk.git
Set-Location llama-trunk
go build -o llama-trunk.exe ./src
```

Save the YAML from the [source build example](#build-from-source) as `config.yaml` alongside the
executable. From that directory, set the token and start the router.

```powershell
$env:LLAMA_TRUNK_TOKEN = 'replace-with-your-own-token'
.\llama-trunk.exe serve config.yaml
```

Use an `exec` argument list for a native backend executable, for example
`exec: ['C:\Models\llama-server.exe', '--port', '8080']`. Windows stops
the entire managed process tree when the router exits. Local process RAM
and VRAM figures are unavailable on Windows.

## Optional voice chat

Use your existing chat model for spoken conversations. Parakeet or Whisper
transcribes your question. Supertonic 3 or Piper reads the reply aloud.
Switch voices during a conversation or in **Settings → Speech model and
voice**. The [voice setup guide](docs/voice.md) includes CPU installation,
model downloads and a complete configuration for local voice services.

For a service already running behind a proxy, add a [named node](docs/routing.md#backend-selection)
under the active topology's `nodes` and omit `exec`.

```yaml
- name: supertonic
  url: https://speech.example.org
```

Set `enabled: false` to skip a node without removing its configuration.

## Topology memory

The chat topology and `/trunk/v1/topology` detect GPUs automatically.
`node.host_memory` describes the host, `node.memory` the router process,
and `memory` the home backend when available. Each `gpus` entry identifies
one device. Missing measurements appear as a dash. Shared allocations
are excluded from dedicated VRAM totals.

- Linux combines NVIDIA (`nvidia-smi`), AMD Radeon (amdgpu sysfs), and
  Intel Arc or integrated graphics (Xe or i915 DRM) on the same host.
  Optional `lspci` supplies device names. AMD reports the VRAM pool,
  including firmware-reserved memory on APUs. Intel needs access to its
  render device and can hide global usage from unprivileged processes.
  Process figures use NVIDIA compute accounting or available DRM client
  counters. Linux RAM figures use proportional set size when available.
- On Apple Silicon, macOS reports estimated host RAM usage and GPU
  allocations from unified memory when IOGPU exposes them. GPU allocations
  are host-wide. Process RAM uses RSS.

Each router collects its own measurements. A remote plain OpenAI backend
without topology data cannot report its host memory through this API.

## Node UIs

The topology panel shows, next to the hardware icon of every node that
reports hardware, an icon that opens the node's own web UI in a new tab
through `/trunk/v1/ui/<node>` (the tab requires TLS: the session cookie is
Secure). When a home backend is configured, the root row opens its UI
through `/trunk/v1/ui/default/`. If a node already uses that name, the router
prepends underscores until the name is free and reports it as `homeUIName`
in the topology. Nodes with logs — local `exec` output or a
gateway exporting its own — also get a logs icon that streams that node's
lines into the model-logs drawer (`/trunk/v1/logs/<node>`). The router proxies that prefix: it strips it
on the way out and rewrites root-relative URLs in the node's HTML, JS and
CSS back onto the prefix on the way in, so the UI loads as if it were
local. Nodes behind chained trunks resolve the same way.

The client token never rides in the URL: an authenticated call to
`/trunk/v1/ui-session` mints an opaque, HttpOnly, path-scoped session
cookie and the tab authenticates with it. If a node's UI demands an API
key, the router tries the common methods — it injects a configured node key
server-side, passes a browser-supplied `Authorization` through for UIs that
ask for the key themselves, and scopes a node session cookie to the node's
prefix — but it does not always work; non-standard auth (OAuth, passkeys,
…) stays the user's business and may not work through the proxy.

## Documentation

The quick start connects the router to one backend. These guides cover more advanced setups:

| Guide | Contents |
| --- | --- |
| [Routing and topology](docs/routing.md) | How model IDs map to backends, chaining, `default` and `nodes`, node parameters, multi-gateway setup |
| [Client API keys](docs/api-keys.md) | One token or a list, per-client access, revocation |
| [LAN discovery and pairing](docs/discovery.md) | Advertise routers, `pair nodes`, token profiles, troubleshooting |
| [API endpoints](docs/endpoints.md) | OpenAI-compatible routes, management endpoints, log streaming, and the [OpenAPI specification](docs/openapi.yaml) |
| [Voice setup](docs/voice.md) | Parakeet, Whisper, Supertonic 3, Piper, model downloads, switching voices |
| [Chat UI](docs/chat-ui.md) | Web tools, attachments, the request inspector, speech to text, [spoken chat](docs/chat-ui.md#spoken-chat-via-trunk) *(beta)*, [live voice](docs/chat-ui.md#live-voice) *(beta)* |

## Development

[go.mod](go.mod) specifies the minimum Go version. Run `make test` and
`make vet` to check changes. In PowerShell, run `go test ./src` and
`go vet ./src`. Release builds target Linux, macOS, and Windows on amd64
and arm64. Run `node --test tests/voice.test.mjs` with Node.js 20+ to check browser audio logic. CI runs the test suite on Linux and Windows.

## License

[MIT](LICENSE), © cz.jcode. Includes code derived from llama-switch
(© Sukarn, MIT). See [NOTICE](NOTICE) for attribution.
