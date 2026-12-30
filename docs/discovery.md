# Discover and pair LAN routers

[← README](../README.md)

> **Use discovery only on a trusted LAN.** Anyone on the network can forge
> the unauthenticated UDP multicast announcements. Before accepting a node,
> verify the IP address and port shown by the CLI against the remote router's
> settings. The CLI sends your token only to the address you approve.

Run `pair nodes` on the machine that will **send** requests. In this example,
the entry router adds the GPU router as `gpu-a`. The GPU router's configuration
stays unchanged during pairing.

## Advertise the GPU router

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

## Pair from the entry router

Run the command in an **interactive terminal** from the router directory.
If standard input or output is redirected, the CLI prints a message to
standard error and exits with status 1 before reading the config or starting
discovery. This also applies when the token is already in the environment.
Neither the configuration nor the shell profile changes in that case.

To add the first backend, you can start with `topologies: {main: {nodes: []}}`
alongside your existing `server` settings. Pair the node before starting the
entry router.

```sh
bin/llama-trunk pair nodes config.yaml
```

On Windows, run `.\llama-trunk.exe pair nodes config.yaml` in PowerShell.
If you omit the path, the CLI uses `LLAMA_TRUNK_CONFIG` or `./config.yaml`.
It selects the [active topology](routing.md#configure-a-topology) using
`TOPOLOGY` and listens for five seconds. The entry router can leave discovery
disabled.

For each new node, follow these steps:

1. Check the displayed IP and port against the remote machine before
   accepting. Anyone on the LAN can send a fake announcement.
2. Enter the path to a trusted CA PEM file for a private certificate, or
   press Enter to use system roots.
3. Enter one of the remote router's [client keys](api-keys.md) at the prompt
   (your input is hidden), or confirm that the CLI should use the suggested
   environment variable if it is already set. Pairing checks that `/trunk/v1/health` requires authentication
   and accepts that key.
4. After the node is saved, choose whether to load the token from your
   shell profile. Review the paths in the prompt. Press Enter to leave
   the profile unchanged, or type `y` to save the key.

## Load the token from your shell profile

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

## Check the result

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

## Troubleshoot pairing

| Symptom | What to check |
| --- | --- |
| No routers found | Check the GPU router's startup log for `advertising gpu-a`. Check that the listener uses a LAN IPv4 address and that the network allows multicast on UDP port 41808. |
| Node skipped | Check for an existing name or URL in the active topology and for a reference to the generated token variable in the config file. |
| Certificate verification failed | Check the advertised IP against the certificate's IP subject alternative names. For a private CA, supply its PEM file on the entry machine. |
| Expected HTTP 200, got 401 | Check the remote client token, including any previously exported value on the entry machine. |
| Expected HTTP 401, got 200 | The remote endpoint accepted an anonymous request. Check that the remote process has a client key configured and that the address is correct. |