# Docker deployment

The default image is `ghcr.io/killerprojecte/antigravity-protocol:latest`.
This revision builds the audited native CLI 1.5.32 protocol profile for **Linux/amd64 with
GOAMD64=v1**, a C runtime and CA certificates. It runs as non-root UID 65532.
There is no separate database service and no local Go/compiler requirement.
The `latest` image advances only after this revision is merged into `main` and the
publication workflow succeeds; a feature branch does not publish that tag.

## Start with generated settings

Install Docker Engine 20.10 or later (or Docker Desktop) and Docker Compose v2.
The default native image is for an x86-64 host; running it on ARM requires
emulation and is not the audited deployment target.

```sh
git clone https://github.com/killerprojecte/antigravity-protocol.git
cd antigravity-protocol
./scripts/docker-start.sh
```

The script performs these steps:

1. Creates `.env` with a random 32-byte key encoded as 64 hexadecimal characters.
2. Creates `config.docker.json` from the advanced settings example.
3. Pulls the configured image and starts Compose, waiting for a healthy process.

It only creates missing files. Running it again keeps an existing key and all
configuration edits. `.env` is created with mode 0600; the nonsecret JSON has
mode 0644 so the non-root container can read the bind mount. Neither generated
file is committed to Git or included in an image build context.

To configure settings before the first start:

```sh
./scripts/docker-start.sh --init-only
# Edit .env and, if needed, config.docker.json.
docker compose pull
docker compose up -d --wait
```

For manual setup, copy `.env.example` to `.env` and
`config.docker.example.json` to `config.docker.json`, then fill `AGP_API_KEY`
with a random value of at least 16 characters. The example intentionally has
no shared default credential. Keep the JSON readable by container UID 65532;
the API key belongs in `.env`, not in this JSON file.

## One .env for the API key and common settings

Compose reads `.env` automatically; there is no need to export the gateway key
in the shell that starts Docker. Keep the generated key or replace it with your
own. The key authenticates both the dashboard and the Responses API. It is
independent of Google OAuth and is not a Google AI Studio key.

| .env variable | Default | Meaning |
|---|---|---|
| `AGP_API_KEY` | generated on first setup | Gateway authentication, at least 16 characters |
| `AGP_IMAGE` | `ghcr.io/killerprojecte/antigravity-protocol:latest` | Image tag or digest |
| `AGP_BIND_HOST` | `127.0.0.1` | Host interface receiving connections |
| `AGP_PORT` | `8787` | Host port |
| `AGP_CONFIG_FILE` | `./config.docker.json` | Advanced settings file on the host |
| `AGP_ROUTE` | `ccpa` | Native inference route |
| `AGP_PROMPT_BRIDGE` | `true` | Set `false` for explicit legacy prompt passthrough |
| `AGP_PROMPT_PROFILE` | empty | Keep the JSON setting (default `auto`), pin a [harness profile](PROMPT_COMPATIBILITY.md#静态行为模板), or set `client` for header-only selection |
| `AGP_PROXY_URL` | empty | Outbound HTTP/HTTPS/SOCKS proxy for OAuth and inference |

The container always uses `AGP_LISTEN=0.0.0.0:8787` and `AGP_STATE_DIR=/data`.
`AGP_PORT` changes the host mapping, not the internal application port. Compose
also sets `AGP_CONFIG=/etc/antigravity/config.json`, so `serve`, `login`,
`accounts`, `models`, `client-config` and `healthcheck` see the same file.
Explicit `--config` flags take precedence over `AGP_CONFIG`; environment values
still take precedence over fields in that file.

For LAN or remote-host access, change these values in `.env`:

```dotenv
AGP_BIND_HOST=0.0.0.0
AGP_PORT=8787
```

Then recreate the service and open `http://YOUR_SERVER_IP:8787`:

```sh
docker compose up -d --force-recreate --wait
```

The API base URL is that same address plus `/v1`. A different host port is fine;
for example `AGP_PORT=8080` gives `http://YOUR_SERVER_IP:8080/v1`.

Compose follows its usual interpolation precedence: a variable already exported
in the invoking shell overrides its `.env` value. Unset an old shell override
if a changed setting appears not to apply.

## Add your Google account

Open the dashboard at `http://127.0.0.1:8787` (or your configured host address).

1. Copy `AGP_API_KEY` from `.env` into **Gateway connection** and select
   **Connect / refresh**.
2. Select **Start Google login**, then open the authorization link.
3. Sign in with your Google account, copy the final callback URL back into the
   dashboard, and select **Complete login**.

The default consumer route does not require the Unified checkbox. Unified
business/GCP discovery does not imply full enterprise BAIC/Vertex routing;
the supported routes and limits are described in the protocol audit.

The terminal alternative is:

```sh
docker compose exec antigravity-protocol /antigravity-protocol login --no-browser --default
docker compose exec antigravity-protocol /antigravity-protocol accounts list
docker compose exec antigravity-protocol /antigravity-protocol models
```

This uses the hosted callback, so no extra callback port or localhost browser
inside the container is required. Login changes are visible to the running
server; restarting after a successful login is unnecessary.

To import a native token file you already own, stream it through stdin rather
than copying it into the image:

```sh
docker compose exec -T antigravity-protocol /antigravity-protocol \
  accounts import --file - --default < /path/to/your/native-token-file
```

Process health does not mean Google login or model eligibility has completed.
An account-free first boot is healthy and exposes the dashboard, while model
requests need a successfully authorized eligible account.

## Connect OpenCode or Pi

Choose `MODEL_ID` from the account's `models` output. Generate configuration to
a file on the **host** using stdout redirection and an explicit client-facing
base URL, especially if the agent runs on a different machine:

```sh
docker compose exec -T antigravity-protocol /antigravity-protocol \
  client-config --client opencode --model MODEL_ID \
  --base-url http://127.0.0.1:8787/v1 > opencode-provider.json

docker compose exec -T antigravity-protocol /antigravity-protocol \
  client-config --client pi --model MODEL_ID \
  --base-url http://127.0.0.1:8787/v1 > pi-models.json
```

Use the server's real address for remote clients. Merge the generated provider
into the client's existing configuration, preserving unrelated providers. For
older OpenCode releases use `--client opencode-v1`.

The generated configuration references `AGP_API_KEY`; it does not embed a key.
Set that environment variable in the process starting your agent to the value
from this deployment's `.env`. For the generated, unquoted hexadecimal value,
you can load just that field in the client shell:

```sh
export AGP_API_KEY="$(sed -n 's/^AGP_API_KEY=//p' .env)"
```

For an agent running in another Compose service, pass the same `.env` value
into that service and use `http://antigravity-protocol:8787/v1` on the shared
Docker network. Host applications use the published host address instead.

To inspect the authenticated model catalog from the host:

```sh
curl --fail http://127.0.0.1:8787/v1/models \
  -H "Authorization: Bearer $AGP_API_KEY"
```

## Advanced settings and reverse proxies

`config.docker.json` holds concurrency, request size, timeouts, retention,
continuation limits, system guardrails and explicit allowed origins. Keep the
API key and common settings in `.env`. The supplied file starts with:

| Setting | Default |
|---|---:|
| `max_concurrency` | 8 |
| `max_request_bytes` | 33554432 (32 MiB) |
| `request_timeout_seconds` | 1800 |
| `stream_idle_timeout_seconds` | 300 |
| `model_cache_seconds` | 300 |
| `response_ttl_hours` | 24 |
| `max_response_records` | 10000 |
| `max_continuations` | 32 |

If an HTTPS reverse proxy terminates TLS in front of the HTTP container, add the
external dashboard origin to `cors_origins`, for example:

```json
"cors_origins": ["https://agent.example.com"]
```

This is a field in the existing JSON object, not a separate JSON document.
The gateway checks browser origins and does not blindly trust forwarded scheme
headers. Without this setting, dashboard POST operations behind TLS termination
can return an origin error. Preserve the host header in the reverse proxy and
allow long-lived streaming responses without response buffering.

After changing either settings file, recreate the service to reload both the
environment and the mounted file:

```sh
docker compose up -d --force-recreate --wait
```

Prompt mode or guardrail changes require a new conversation because stored
reasoning is bound to its prompt profile. Changing the gateway API key requires
updating the same key in your clients, but does not erase Google accounts.

### Outbound proxy

Set `AGP_PROXY_URL` in `.env`, for example:

```dotenv
AGP_PROXY_URL=http://host.docker.internal:7890
```

Compose provides the `host.docker.internal` host-gateway mapping on Linux.
The proxy must listen on an address reachable from the Docker bridge; a host
proxy bound only to `127.0.0.1` is not reachable at the bridge gateway. A proxy
in another container can instead be addressed by its service name. An empty
value uses a direct connection in this Compose deployment.

## Updates, persistence and diagnosis

Update to the selected tag without replacing settings or the state volume:

```sh
docker compose pull
docker compose up -d --wait
```

Or rerun `./scripts/docker-start.sh`, which preserves existing configuration.
For a fixed build, set `AGP_IMAGE` to a published `sha-...` tag or
`ghcr.io/killerprojecte/antigravity-protocol@sha256:...` digest.

Main builds publish `latest`, `main` and a commit tag; `v*` release tags publish
their corresponding version tags. The publish job uploads the same image that
passed the container and Compose checks. It then uses an empty Docker credential
directory to verify an anonymous pull of the published digest.

Accounts, encryption keys, refresh tokens and response state live in the
`antigravity-state` named volume (by default
`antigravity-protocol_antigravity-state`). Keep the Compose project name stable
when updating. `docker compose down` preserves the volume; `down -v` removes it.
Back up the complete volume while the service is stopped to preserve both data
and encryption keys. The host `.env` and JSON settings should also be retained.

```sh
docker compose ps
docker compose logs --tail=100 -f
docker compose exec antigravity-protocol /antigravity-protocol healthcheck
docker compose exec antigravity-protocol /antigravity-protocol version
curl --fail http://127.0.0.1:8787/healthz
```

Health checks use the gateway executable itself; the image has no shell or curl.
The probe checks the local `/healthz`, bypasses outbound proxy settings and does
not refresh OAuth credentials, contact Google or open the response database.
The root filesystem is read-only; `/data` and a temporary `/tmp` are writable.
Container logs rotate at 10 MiB with three files retained.

## Build and publication details

The workflow tests with the pinned Go compiler, builds the native binary with
`GOAMD64=v1`, and packages that tested binary with `Dockerfile.release`.
The `container` job verifies UID, CA certificates, health, API authentication,
persistence and the same Compose configuration used above. Publishing uses
GitHub's built-in `GITHUB_TOKEN` with `packages: write`; no repository PAT secret
is needed for a normal linked package.

For maintainers creating a new package: GHCR initially creates packages as
private even for a public source repository. Set the package visibility to
**Public** in its package settings, then rerun a failed anonymous-pull gate.
Repository linkage alone does not make a container publicly downloadable.
See [GitHub's registry documentation](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)
and [package access settings](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility).

To build the default native image from source locally:

```sh
docker build -t antigravity-protocol:local .
```

Set `AGP_IMAGE=antigravity-protocol:local` in `.env`, then start with
`docker compose up -d --wait`; the bootstrap script's pull step is intended for
registry images. `Dockerfile.standard` is an alternative ordinary-Go source
build for other architectures. It does not preserve the audited native TLS
profile. Full protocol coverage remains limited to the branches documented in
the [CLI audit](AUDIT_1.5.28.md).
