# <img src="chat/assets/logo.svg" width="40" height="40" alt=""> llama-trunk

[![CI](https://github.com/cz-jcode/llama-trunk/actions/workflows/ci.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/ci.yml)
[![CodeQL](https://github.com/cz-jcode/llama-trunk/actions/workflows/codeql.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/codeql.yml)
[![Codacy grade](https://app.codacy.com/project/badge/Grade/dbe4f50956e44526aeb1167e957c1c1d)](https://app.codacy.com/gh/cz-jcode/llama-trunk/)
[![Dependency licenses](https://github.com/cz-jcode/llama-trunk/actions/workflows/dependency-licenses.yml/badge.svg)](https://github.com/cz-jcode/llama-trunk/actions/workflows/dependency-licenses.yml)
[![Dependabot](https://img.shields.io/badge/dependabot-active-blue?logo=dependabot)](https://github.com/cz-jcode/llama-trunk/network/updates)
[![Release](https://img.shields.io/github/v/release/cz-jcode/llama-trunk)](https://github.com/cz-jcode/llama-trunk/releases)

llama-trunk brings models from multiple machines together behind **one
OpenAI-compatible endpoint and one model list**.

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
The optional [built-in chat](#built-in-chat-ui-optional) runs without a
separate service or server-side database. No Python or Docker required.

## Features

- **Single static binary:** one native executable for Linux, macOS, and
  Windows on amd64 and arm64, with no runtime dependencies.
- **Prefix-based routing & chaining:** route model requests across hosts
  (e.g. `m5pro/embed`, `rtx3080/speech/whisper`).
- **[LAN discovery and pairing](#discover-and-pair-lan-routers)** lets you
  find nearby routers and add them to the active topology with `pair nodes`.
- **Process supervision:** `exec` nodes are started at boot, their output is
  relayed to the log, and the whole process tree is terminated with the
  gateway.
- **TLS and access control:** TLS termination, custom CA bundles, CORS
  policies, [per-client keys](#client-api-keys), and per-node
  bearer tokens.

## Routing architecture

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

An unknown node prefix or a request for a bare model ID without a configured
home backend returns HTTP 400.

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
from the source example as `config.yaml` alongside the executable. If your
backend requires a token, add and export `SWITCH_TOKEN` as described above.
Run these commands from the extracted directory so the chat paths resolve.

```bash
export LLAMA_TRUNK_TOKEN='replace-with-your-own-token'
./llama-trunk serve config.yaml
```

Open [the chat UI](http://127.0.0.1:18080/) or use the model-listing command above.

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

## Client API keys

Use the same `server.api_key` field for one token or a list. For one client,
keep the existing configuration.

```yaml
server:
  port: 18080
  api_key: $LLAMA_TRUNK_TOKEN
```

For multiple clients, replace the scalar with a list. Each entry can be
a token or a mapping with a key and an optional description.

```yaml
server:
  port: 18080
  api_key:
    - $TRUNK_OFFICE
    - description: "Entry router"
      key: $TRUNK_ENTRY
```

Without descriptions, the same list fits on one line as
`api_key: [$TRUNK_OFFICE, $TRUNK_ENTRY]`. Export each variable separately.

```bash
export TRUNK_OFFICE='<unique laptop key>'
export TRUNK_ENTRY='<unique router key>'
bin/llama-trunk --require-auth serve config.yaml
```

All keys grant the same client access. Descriptions are local labels. Each
client sends just its own key. Each outbound node still uses one `api_key`.

An empty list, missing list entry secret or duplicate key prevents startup. To revoke access, remove that client's entry
and restart the router. Keep at least one key configured for protected access.
The shared `start.sh` launcher passes `--require-auth` to prevent accidentally
starting without authentication. Direct `serve` allows anonymous access when
no keys are configured.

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
- **`export_logs`** enables [log streaming](#logs) for the selected
  topology and defaults to `false`.

Configure at least one backend in `default` or `nodes`.

### Node parameters

These settings apply both to `default` and to each entry under `nodes`.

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

For plain HTTP or HTTPS with a certificate trusted by the system, omit
`ca_file` and `insecure`. For HTTPS with a private CA, set
`ca_file: .tls/backend-ca.pem` and leave `insecure` at its default.
If you set both, `insecure: true` skips verification at runtime and
the router still validates the CA file at startup.

Use `$VAR` or `${VAR}` for token values and set them in the environment.
Server keys authorize clients. The router uses each node's own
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

## Discover and pair LAN routers

> **Trusted LAN only.** Discovery broadcasts unauthenticated UDP multicast
> announcements; anyone on the network can forge them. Before adding a node,
> pairing shows every announced name and address and you decide which IP
> receives your token; the key is sent and verified only there. Discovery
> itself is **not safe as it stands** — use it only on a local network you
> trust.

Run `pair nodes` on the machine that will **send** requests. In this example,
the entry router adds the GPU router as `gpu-a`. The GPU router's configuration
stays unchanged during pairing.

### Advertise the GPU router

Discovery is off by default. On the router you want to advertise, add
`discovery_name` to the existing HTTPS server configuration and restart it.

```yaml
server:
  host: 0.0.0.0
  port: 18080
  discovery_name: gpu-a
  api_key: $LLAMA_TRUNK_TOKEN
  tls_cert: .tls/cert.pem
  tls_key: .tls/key.pem
```

Choose a unique name of 1–63 ASCII letters, digits or hyphens. Start with a
letter or digit; underscores are rejected because they would collide with the
hyphen in the derived token variable. The name becomes the model prefix. For
the token variable, the CLI converts the name to uppercase and replaces hyphens
with underscores, so `gpu-a` and `GPU-A` would share the same variable.

Use a stable LAN IPv4 address and a certificate that includes that IP address
in its subject alternative names. Every two seconds the router announces its
protocol version, name and HTTPS port on IPv4 multicast group
`239.255.42.17:41808` (UDP). No token is broadcast. Both machines need
multicast connectivity on the default network interface.

### Pair from the entry router

Run the command in an **interactive terminal** from the router directory.
If standard input or output is redirected, the CLI prints a message to
standard error and exits with status 1 before reading the config or starting
discovery. This also applies when the token is already in the environment.
Neither the configuration nor the shell profile changes in that case.

To add the first backend, you
can start with `topologies: {main: {nodes: []}}` alongside your existing
`server` settings. Pair the node before starting the entry router.

```sh
bin/llama-trunk pair nodes config.yaml
```

On Windows, run `.\llama-trunk.exe pair nodes config.yaml` in PowerShell.
If you omit the path, the CLI uses `LLAMA_TRUNK_CONFIG` or `./config.yaml`.
It selects the [active topology](#configure-a-topology) using `TOPOLOGY`
and listens for five seconds. The entry router can leave discovery disabled.

For each new node, follow these steps.

1. Check the displayed IP and port against the remote machine before
   accepting. Anyone on the LAN can send a fake announcement.
2. Enter the path to a trusted CA PEM file for a private certificate, or
   press Enter to use system roots.
3. Enter one of the remote router's existing client keys at the hidden
   prompt, or confirm use of the suggested environment variable if already
   set. Pairing checks that `/trunk/v1/health` requires authentication
   and accepts that key.
4. After the node is saved, choose whether to load the token from your
   shell profile. Review the paths in the prompt. Press Enter to leave
   the profile unchanged, or type `y` to save the key.

### Load the token from your shell profile

With your approval, the CLI saves the token in plaintext in
`~/.config/llama-trunk/LLAMA_TRUNK_GPU_A_TOKEN.env` with permissions `0600`.
It appends a command to source that file from `~/.bashrc` (Bash),
`~/.zshrc` (Zsh, respecting `ZDOTDIR`), or `~/.profile` (sh, dash, ksh).
It skips symbolic links and existing variable references in the profile
and never overwrites an existing token file.

Run the reload command printed by the CLI in your current shell. For Bash,
you can check that the variable is available without printing its value.

```sh
. ~/.bashrc
test -n "$LLAMA_TRUNK_GPU_A_TOKEN" && echo "Token loaded"
```

If you decline or the CLI cannot identify your profile, set the variable
manually. Replace the placeholder with the remote key.

```sh
export LLAMA_TRUNK_GPU_A_TOKEN='<remote API key>'
```

In PowerShell, add `$env:LLAMA_TRUNK_GPU_A_TOKEN = '<remote API key>'`
to your profile. If the router runs as a service, set the variable in the
service environment instead.

### Check the result

Each verified node is saved immediately. For a GPU router at `192.168.1.50`
with a private CA, the new entry under `topologies.main.nodes` looks like this.

```yaml
- name: gpu-a
  url: https://192.168.1.50:18080
  api_key: $LLAMA_TRUNK_GPU_A_TOKEN
  ca_file: .tls/gpu-ca.pem
```

Reload the environment and restart the entry router. Request `GET /v1/models`
from it using its own client token. A model named `llama` on the GPU router
should now appear as `gpu-a/llama`. You can remove `discovery_name` and
restart the GPU router to stop announcements while keeping the route.

The YAML writer may reformat the file. Pairing creates a one-way route.
It does not update addresses after a DHCP change.

### Troubleshoot pairing

| Symptom | What to check |
| --- | --- |
| No routers found | Check the GPU router's startup log for `advertising gpu-a`. Check that the listener uses a LAN IPv4 address and that the network allows multicast on UDP port 41808. |
| Node skipped | Check for an existing name or URL in the active topology and for a reference to the generated token variable in the config file. |
| Certificate verification failed | Check the advertised IP against the certificate's IP subject alternative names. For a private CA, supply its PEM file on the entry machine. |
| Expected HTTP 200, got 401 | Check the remote client token, including any previously exported value on the entry machine. |
| Expected HTTP 401, got 200 | The remote endpoint accepted an anonymous request. Check that the remote process has a client key configured and that the address is correct. |

## Management & OpenAI endpoints

The [OpenAPI specification](docs/openapi.yaml) documents the `/trunk/v1`
endpoints, including the SSE log stream and the JSON-RPC page reader.

| Path | Purpose |
| --- | --- |
| `/` | Chat UI. Disable it with `ui.enabled: false`. |
| `/health` | Liveness probe. No client token required. |
| `/v1/*` | OpenAI-compatible API, including model listing, chat completions, embeddings, and multipart audio transcriptions. |
| `/trunk/v1/*` | Read-only management API with `status`, `topology`, `loaded`, `health`, and optional `logs`. |
| `/trunk/v1/mcp` | Authenticated MCP endpoint for reading public pages. |

Token-protected endpoints accept `Authorization: Bearer …` or `X-Api-Key`.

### Logs

To expose `/trunk/v1/logs`, set `export_logs: true` in the active topology.
Access is limited to loopback and directly connected subnets, with token
authentication if configured.

- If the topology has a `default` backend, the router forwards log
  requests to that backend's `/admin/logs`, whether the backend was
  started by the router or separately.
- If the topology has no `default` backend and has local `exec` nodes,
  the router streams output from those processes.
- Otherwise, the router tries to relay logs from a chained trunk. Enable
  `export_logs` on each trunk in the path.

## Built-in chat UI (optional)

Open `/` for the chat UI. The release archive includes the HTML and assets
in `chat/`. The router loads them from disk and serves assets under
`/chat/` without a separate build step. For headless deployments, set
`ui.enabled: false`.

The chat renders Markdown with tables, code blocks, and clickable links and
shows background tool activity. Enable the stall guard in Settings to get
a **Nudge** button when a request stops producing output. The timeout is
configurable and defaults to 30 seconds.

![Chat UI showing recent conversations, a Go SSE example, and the discovered topology](docs/screens/chat-features.png)

### Web tools in chat

Enable search, news, or Wikipedia in chat settings. A model that supports
OpenAI-style function calling can request lookups and use the results in its
answer. The browser sends the requested queries directly to the enabled
providers without the llama-trunk token. Search uses DuckDuckGo Instant Answers
with a Wikipedia fallback. News uses GDELT and Hacker News.

The server makes the page reader available by default when any client key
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

## Development

[go.mod](go.mod) specifies the minimum Go version. Run `make test` and
`make vet` to check changes. In PowerShell, run `go test ./src` and
`go vet ./src`. Release builds target Linux, macOS, and Windows on amd64
and arm64. CI runs the test suite on Linux and Windows.

## License

[MIT](LICENSE), © cz.jcode. Includes code derived from llama-switch
(© Sukarn, MIT). See [NOTICE](NOTICE) for attribution.
