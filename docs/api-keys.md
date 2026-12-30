# Client API keys

[← README](../README.md)

Set `server.api_key` to a single token or a list of tokens. For one client,
use a single token:

```yaml
server:
  port: 18080
  api_key: $LLAMA_TRUNK_TOKEN
```

For multiple clients, use a list. Each entry can be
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

All keys grant the same permissions. Descriptions are local labels only.
Each client sends its own key in the `Authorization: Bearer …` or `X-Api-Key`
header. For outbound requests, the router uses the destination
[node's `api_key`](routing.md#node-parameters).

The router refuses to start if the list is empty, an entry has no key, or
two entries use the same key. To revoke a client's access, remove its entry
and restart the router. Keep at least one key configured to require authentication.

The shared [`start.sh`](../start.sh) launcher passes `--require-auth` to prevent accidentally
starting without authentication. Direct `serve` allows anonymous access when
no keys are configured.