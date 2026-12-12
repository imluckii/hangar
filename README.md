# Hangar

**One local endpoint for every AI account you operate.**

Hangar is a self-hosted proxy. Sign in to your AI accounts once, then point
your tools at one address. It sends each request to an account that has
quota left and records what every call used.

This is the first public release.

> **Heavily tested on my own subscriptions.** I run Hangar on my own
> subscriptions every day, and have for about six weeks. It gets better the
> more I use it: bugs get fixed and features get added as real work shows
> what is missing.

> **Everything stays local.** Credentials, usage history and settings live on
> your machine, and there is no telemetry. The only thing Hangar sends
> anywhere is your request to the AI provider you connected.

## What it does

- **One endpoint** for `/v1/chat/completions`, `/v1/responses`,
  `/v1/messages` and `/v1/models`.
- **Accounts with failover.** Pool several accounts per provider. A request
  that hits a limit moves to the next account with quota left.
- **A panel** for accounts and quota windows, keys, routing, model visibility,
  a live request feed, and usage and speed views.
- **A key per machine.** Mint one for each machine or tool and revoke it in
  one place.
- **Custom providers.** Any OpenAI-compatible API, with its own login and
  quota read.

## Quick start

Linux with systemd (x86_64 or arm64), `curl` and `sudo`. No Go or Node.

```sh
TAG=v1.0.0
curl -fsSLO "https://github.com/imluckii/hangar/releases/download/$TAG/install.sh"
curl -fsSLO "https://github.com/imluckii/hangar/releases/download/$TAG/sha256sums"
grep ' install.sh$' sha256sums | sha256sum -c -
sudo sh install.sh --version "$TAG"
```

The installer verifies the download, installs `/usr/local/bin/hangar` as a
hardened systemd service, and starts it on `http://127.0.0.1:8080`. Over SSH:

```sh
ssh -N -L 8080:127.0.0.1:8080 <ssh-user>@<server>
```

Open that address and set the admin password. Enable a provider in
`/var/lib/hangar/config.yaml` (see [Providers](#providers)) and restart with
`sudo systemctl restart hangar`, then add an account:

```sh
sudo -u hangar -H hangar login --config /var/lib/hangar/config.yaml codex
```

Create a key under **API keys**, then point a tool at `http://127.0.0.1:8080/v1`.

## Providers

| Provider | Sign in with |
|---|---|
| Codex (`codex`) | ChatGPT plan |
| Claude (`claude`) | Claude subscription |
| Grok (`grok`) | Grok subscription |
| OpenCode Go (`opencode-go`) | API key |
| Z.ai (`zai`) | Coding plan key |
| Custom | Any OpenAI-compatible API key |

**All built-in providers are off by default.** Enable one and restart:

```yaml
providers:
  codex:
    enabled: true
```

Hangar does not grant access to an upstream service. Connecting a
subscription account is your own decision: every provider's terms are
different, and [docs/providers.md](docs/providers.md) lists the restrictions
and the API-key alternative for each.

## Stays on your machine

- Credentials live in files under `data_dir`, never in `config.yaml`.
- Usage history is a local SQLite file. Requests are kept 30 days.
- Keys are stored hashed and can be limited to specific accounts.
- The panel listens on loopback until an admin password is set. Put TLS in
  front before reaching it from another network.

More in [docs/security.md](docs/security.md).

## Operating it

```sh
hangar status       # service, version, accounts, health
hangar logs -f      # follow the journal
sudo hangar update  # newest release, verified, with automatic rollback
```

Other machines, backups and the T3 Code sync: [docs/operations.md](docs/operations.md).

## Build

Go 1.27.5+ and Node `^20.19 || >=22.12`.

```sh
make build       # panel + binary
make test vet fmt
```

Releases are built by CI from a tag: [docs/releasing.md](docs/releasing.md).

## Docs

[Configuration](docs/configuration.md), [Providers](docs/providers.md),
[Operations](docs/operations.md), [Security](docs/security.md),
[Observability](docs/observability.md), [Releasing](docs/releasing.md),
[Design system](docs/design-system.md), [Third-party notices](THIRD-PARTY.md),
[Security policy](SECURITY.md).
