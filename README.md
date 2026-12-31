# Hangar

**One local endpoint for every AI account you operate.**

Hangar is a self-hosted proxy. Sign in to your AI accounts once, then point your tools at one address. It routes each request to an account with quota left and records what every call used.

> **Tested on real daily use.** I have run Hangar on my own subscriptions for about six weeks. Bugs get fixed and rough edges get smoothed out as real work turns them up.

> **Everything stays on your machine.** Credentials, usage history and settings stay local, with no telemetry. From v1.2.0, the panel checks GitHub's release list for a newer version (one anonymous request; set `updates.check: false` to turn it off). Everything else goes only to the AI providers you connect.

## Quick start

Needs Linux with systemd (`x86_64` or `arm64`), `curl`, `jq` and `sudo`. No Go or Node.

1. **Install Hangar**

   ```sh
   curl -fsSL https://github.com/imluckii/hangar/releases/latest/download/install.sh | sudo sh
   ```

   This installs the latest release, verifies the binary's SHA-256 itself, and starts the service on `http://127.0.0.1:8080`. Want to verify the script first or pin a version? See [docs/operations.md](docs/operations.md#installer-options).

2. **Set up in the panel**

   Open `http://127.0.0.1:8080`. On a remote server, forward the port over SSH first:

   ```sh
   ssh -N -L 8080:127.0.0.1:8080 <user>@<server>
   ```

   Set your admin password, add an account under **Settings -> Accounts**, and create a key under **Settings -> Keys & devices -> Create key**. If you prefer the terminal, `hangar login` is documented in [docs/providers.md](docs/providers.md).

3. **Point your tool at Hangar**

   Use `http://127.0.0.1:8080/v1` as the base URL with the key you just created.

## What it does

- **One endpoint** for `/v1/chat/completions`, `/v1/responses`, `/v1/messages` and `/v1/models`.
- **Pooled accounts with failover.** When an account hits a limit, requests move to another account with quota left.
- **Built-in panel** for usage, insights, a live request feed, accounts and quota windows, keys, routing and model visibility.
- **Scoped API keys.** Mint a key per tool or machine, limit it to specific accounts, and revoke it in one place.
- **Custom providers.** Connect any OpenAI-compatible API.

## Providers

| Provider | Sign in with | Default |
|---|---|---|
| Codex (`codex`) | ChatGPT plan | On |
| Claude (`claude`) | Claude subscription | On |
| Grok (`grok`) | Grok subscription | Off |
| OpenCode Go (`opencode-go`) | API key | Off |
| Z.ai (`zai`) | Coding plan key | Off |
| Custom | Any OpenAI-compatible API key | Add in Settings |

Codex and Claude are on by default since v1.2.0; set `enabled: false` under either to turn it off. Grok, OpenCode Go and Z.ai stay off until you enable them in `/var/lib/hangar/config.yaml` and restart:

```yaml
providers:
  grok:
    enabled: true
```

Hangar does not grant access to an upstream service. Connecting a subscription account is your own decision under that provider's terms. [docs/providers.md](docs/providers.md) lists each provider's restrictions and API-key alternative.

## Stays on your machine

- Credentials live in files under `data_dir`, never in `config.yaml`.
- Usage history is a local SQLite file (30-day default retention).
- Consumer keys are stored as SHA-256 hashes and can be scoped to specific accounts.
- The panel listens only on loopback until an admin password is set. Put TLS in front before reaching it from another network.

More in [docs/security.md](docs/security.md).

## Updates and operating it

From v1.2.0, the panel shows when a newer version is available and updates with one button in the panel (`updates.check: false` disables update checks; `updates.repo` points at a fork).

From the terminal:

```sh
hangar status       # service, version, accounts, health
hangar logs -f      # follow the journal
sudo hangar update  # update from the terminal, verified with rollback
```

See [Releases](https://github.com/imluckii/hangar/releases) for what changed in each version, and [docs/operations.md](docs/operations.md) for connecting other machines, backups and T3 Code sync.

## Build from source

Go 1.27.5+ and Node `^20.19 || >=22.12`.

```sh
make build       # panel + binary
make test vet fmt
```

For the panel alone, `npm --prefix web run dev` starts Vite with `/api`, `/v1` and `/health` forwarded to a development engine on `http://127.0.0.1:8099` (`HANGAR_DEV_ENGINE` selects another). `npm --prefix web run lint`, `test` and `build` are the panel checks. The browser suites under `web/tests/` need Python Playwright with its Chromium build (`python3 -m pip install playwright && python3 -m playwright install chromium`; `HANGAR_TEST_CHROME` reuses an existing Chromium) and run against the built panel with disposable accounts: `HANGAR_TEST_OUTPUT=.work/<suite> python3 web/tests/<suite>.py`.

Releases are built by CI from a pushed `vX.Y.Z` tag.

## Docs

- [Configuration](docs/configuration.md): `config.yaml` reference
- [Providers](docs/providers.md): sign-in, restrictions and API-key alternatives
- [Operations](docs/operations.md): verified installs, other machines, updates, backups and T3 Code
- [Security](docs/security.md): trust boundaries, TLS, keys and rotation
- [Observability](docs/observability.md): structured logs, request IDs and journal queries
- [Third-party notices](THIRD-PARTY.md), [Security policy](SECURITY.md)
