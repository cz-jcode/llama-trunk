# llama-trunk

[![CI](https://github.com/cz-jcode/llama-trunk/actions/workflows/ci.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/ci.yml)
[![CodeQL](https://github.com/cz-jcode/llama-trunk/actions/workflows/codeql.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/codeql.yml)
[![Codacy grade](https://app.codacy.com/project/badge/Grade/dbe4f50956e44526aeb1167e957c1c1d)](https://app.codacy.com/gh/cz-jcode/llama-trunk/)
[![Dependency licenses](https://github.com/cz-jcode/llama-trunk/actions/workflows/dependency-licenses.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/dependency-licenses.yml)
[![Dependabot](https://img.shields.io/badge/dependabot-active-blue?logo=dependabot)](https://github.com/cz-jcode/llama-trunk/network/updates)
[![Release](https://img.shields.io/github/v/release/cz-jcode/llama-trunk)](https://github.com/cz-jcode/llama-trunk/releases)

llama-trunk is a lightweight, self-hosted gateway that gives your inference
servers one OpenAI-compatible endpoint. Use it with an existing API client or
open the built-in chat UI in your browser. The gateway handles HTTPS, CORS, and
an optional client token. Each backend manages its own models and GPU memory.

## How routing works

```mermaid
graph LR
    accTitle: Request routing through llama-trunk
    accDescr: A client connects to llama-trunk, which routes requests to a home backend, a standalone server, or another gateway.
    client["API client or chat UI"] --> trunk["llama-trunk"]
    trunk -->|llama| home["Home backend"]
    trunk -->|embed| metal["m5pro: OpenAI-compatible server"]
    trunk -->|speech/whisper| gpu["rtx3080: llama-trunk"]
    gpu -->|whisper| speech["speech: transcription server"]
```

A model ID without a node prefix, such as `llama`, goes to the home backend
(`default`). A model ID like `m5pro/embed` goes to the node named `m5pro`,
which receives `embed`. You can chain gateways the same way. A request for
`rtx3080/speech/whisper` reaches the `speech` node as `whisper`. If a request
names an unknown node or needs a home backend you haven't set up, the
router returns HTTP 400.

`GET /v1/models` lists models using the IDs clients should send back. The
router fetches catalogs concurrently and skips models from unreachable nodes.
Catalog and topology discovery stop at a depth of six.

## Quick start

Prerequisites

- Git, Bash, and Make.
- Go 1.26.12 or newer on `PATH`. See [go.mod](go.mod) for the minimum version.
- An OpenAI-compatible backend listening at `http://127.0.0.1:8080`.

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

### Windows

Extract the Windows release ZIP, or clone the repository and build from
PowerShell with Go on `PATH`.

```powershell
git clone https://github.com/cz-jcode/llama-trunk.git
Set-Location llama-trunk
go build -o llama-trunk.exe ./src
```

Save the YAML from the Quick start above as `config.yaml` alongside the
executable. From that directory, set the token and start the router.

```powershell
$env:LLAMA_TRUNK_TOKEN = 'replace-with-your-own-token'
.\llama-trunk.exe serve config.yaml
```

Use an `exec` argument list for a native backend executable, for example
`exec: ['C:\Models\llama-server.exe', '--port', '8080']`. Windows stops
the entire managed process tree when the router exits. Local process RAM
and VRAM figures are unavailable on Windows.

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
- **`export_logs`** is optional and defaults to `false`. It enables
  `/trunk/v1/logs` for the selected topology. It is only effective when
  logs exist: relayed output of an `exec` node or a chained trunk with its
  own exec logs; pure remote backends produce none.

Configure at least one backend in `default` or `nodes`.

### Node parameters

These settings apply both to `default` and to each entry under `nodes`;
`export_logs` is the exception — it is set per topology.

| Parameter | Required? | Default | What it does |
| --- | --- | --- | --- |
| `url` | Yes | | Base URL of the backend, starting with `http://` or `https://`. The router appends API paths such as `/v1/models`. |
| `name` | Yes under `nodes`. Optional for `default`. | Unset | Under `nodes`, this becomes the model ID prefix. Names in the list must be unique and cannot contain `/`. On `default`, it only labels the backend. |
| `api_key` | No | Unset | Token sent to this backend as `Authorization: Bearer …`. An empty value sends no token. |
| `exec` | No | Unset | Starts a local backend process and stops its process tree when the router shuts down. Use an argument list to launch directly, or a string to run through `sh -c` on Unix or `cmd.exe` on Windows. When omitted, the router connects to an already running backend. |
| `retries` | No | `0` | Number of times to restart an `exec` process after it exits. With `0`, it runs once. |
| `ca_file` | No | Unset | Path to a PEM file containing trusted CA certificates. Adds those certificates to the system roots used to verify this HTTPS backend. The router validates the file at startup. |
| `insecure` | No | `false` | Set to `true` to skip HTTPS certificate and hostname verification for this backend. |
| `cache_seconds` | No | `5` | How long to reuse a fetched model catalog. Set to `0` to use the default. |
| `timeout_seconds` | No | `5` | Time limit for fetching the catalog, including any follow-up probe to identify the backend type. Set to `0` to use the default. |
| `export_logs` | No | `false` | Topology-level switch, listed here for discoverability: exposes `/trunk/v1/logs`. Valid only for `exec` backends — their relayed output (or a chained trunk with its own exec logs); pure remote nodes produce none. |

For plain HTTP or HTTPS with a certificate trusted by the system, omit
`ca_file` and `insecure`. For HTTPS with a private CA, set
`ca_file: .tls/backend-ca.pem` and leave `insecure` at its default.
If you set both, `insecure: true` skips verification at runtime and
the router still validates the CA file at startup.

Use `$VAR` or `${VAR}` for token values and set them in the environment.
The server token authorizes clients. The router uses each node's own
`api_key` for requests to that node. `config.yaml` is ignored by Git.
If you already use a separate launcher for your home backend, `start.sh`
accepts its command through `SWITCH_START`.

### Example: One entry point for two gateways

The diagram above uses two llama-trunk instances. Replace the `topologies`
section in the quick start with the following on both machines. Use hostnames
that resolve on your network. On the GPU machine, listen on an address the
main gateway can reach and configure HTTPS with a trusted certificate.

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

## API and logs

| Path | Purpose |
| --- | --- |
| `/` | Chat UI. Disable it with `ui.enabled: false`. |
| `/health` | Liveness probe. No client token required. |
| `/v1/*` | OpenAI-compatible API, including model listing, chat completions, embeddings, and multipart audio transcriptions. |
| `/trunk/v1/*` | Read-only management API with `status`, `topology`, `loaded`, `health`, and optional `logs`. |
| `/trunk/v1/mcp` | Authenticated MCP endpoint for reading public pages. |

Token-protected endpoints accept `Authorization: Bearer …` or `X-Api-Key`.

### Web tools in chat

Enable search, news, or Wikipedia in chat settings. A model that supports
OpenAI-style function calling can request lookups and use the results in its
answer. The browser sends the requested queries directly to the enabled
providers without the llama-trunk token. Search uses DuckDuckGo Instant Answers
with a Wikipedia fallback. News uses GDELT and Hacker News.

The server makes the page reader available by default when `server.api_key`
is configured. **Read public web pages** is off in chat settings until you
enable it. Turning off that checkbox cancels pending reads and hides the tool
from new model requests. Set `server.page_reader: false` to disable the endpoint
for all clients. Deployments without a client token leave it disabled.

The embedded Streamable HTTP MCP endpoint is `POST /trunk/v1/mcp`. MCP
clients authenticate with the router's bearer token. The `read_web_pages`
tool reads up to four URLs concurrently and returns Markdown, source URLs,
and links. Each batch has an eight-second deadline, with a 512 KiB input
limit and an 8 KiB Markdown limit per page. The reader accepts public
HTTP(S) URLs on default ports. It blocks private destinations on redirects
and sends no browser cookies or router credentials to sites. Pages that
require client-side JavaScript rendering need a separate browser tool.

### Attach files

Use **Attach files** to select local files, or paste an image into the
composer. Choose **Send as** for each attachment before sending. The browser
can send PDF pages as images to a vision model, including pages from scanned
documents. Select up to four consecutive pages per PDF attachment, or choose
**Text** to use the selectable text when present. Text files can be sent as
text as well.

**Original file** sends a file content part to the selected backend. Choose
this option for backends that accept the selected file type. Sent attachments
are stored with the chat in the browser and can be reused after a reload.
If the backend rejects the first request before replying, the composer keeps
the attachments available so you can change the sending mode or backend.

### Copy chat messages and inspect requests

Use the copy icon beside a message for its readable text. The source icon
beside a sent message or reply shows the actual request and response bodies
seen by the browser, including tool definitions, streaming events, and
follow-up requests for tool calls. Choose JSON, YAML, or Raw. Copy either body
or both in the selected format. Raw preserves the original body text.
Sources are saved in the browser with the chat. Request headers are excluded.

Use the conversation icon to view or copy the whole chat as text, JSON, or
YAML. This view includes messages and attachment details. Use a message's
source icon to inspect the actual attachment data sent to the backend.

### Speech to text in chat

Set `ui.transcription_model` to a model ID such as
`speech/whisper-large-v3-turbo`. Configure `speech` as a regular node
pointing to a backend that offers `POST /v1/audio/transcriptions`. For a
model served by `default`, use its bare ID. The model ID must match what
your backend accepts after the router strips the node prefix.

The chat can upload an audio file or record from the microphone and add
the transcript to the draft. Recording requires HTTPS or localhost and
a supported browser. Audio is sent to this router when you select a file
or stop a recording. Leave the setting empty to hide these controls.

### Logs

To expose `/trunk/v1/logs`, set `export_logs: true` in the active topology.
Access is limited to loopback and directly connected subnets, with token
authentication if configured. For log relay through chained trunks, enable
`export_logs` on each trunk in the path.

## Development

[go.mod](go.mod) specifies the minimum Go version. Run `make test` and
`make vet` to check changes. In PowerShell, run `go test ./src` and
`go vet ./src`. Release builds target Linux, macOS, and Windows on amd64
and arm64. CI runs the test suite on Linux and Windows.

## License

[MIT](LICENSE), © cz.jcode. Includes code derived from llama-switch
(© Sukarn, MIT). See [NOTICE](NOTICE) for attribution.

## Chat UI

The router ships a self-contained chat UI at `/chat` — no build step, no
external assets. It renders Markdown with tables, code blocks, and
clickable links, surfaces background tool activity, and offers an opt-in
stall guard that nudges a stuck request (timeout in seconds in Settings,
default 30).

![Chat UI answering a programming question with a Go code block](docs/screens/chat-features.png)