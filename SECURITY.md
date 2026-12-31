# Security policy

For security researchers and operators reporting a vulnerability in Hangar.

## Supported versions

Security fixes are provided for the current stable release line (`v1.x`). Older tags are not supported once a newer stable tag exists. Fixes ship as a new patch tag.

The supported scope covers the engine (`cmd/hangar`, `internal/*`), the embedded panel (`web/`) and the release tooling (`install.sh`, `scripts/`, CI workflows) at a published tag from this repository.

## Reporting a vulnerability

Use GitHub private vulnerability reporting:

<https://github.com/imluckii/hangar/security/advisories/new>

Do not open a public issue, even if the form is unavailable.

Never post credentials, tokens, password hashes, provider auth files, `config.yaml`, usage database contents or production host details in a public issue, commit or pull request. A hash of a credential is still credential material.

Include, where you can:

- the affected tag or commit and the OS/architecture
- whether the engine is reachable directly or through a TLS proxy
- reproduction steps with synthetic values
- the impact you believe the issue has

## What to expect

- We aim to acknowledge reports within 7 days.
- We confirm affected versions, agree on a private disclosure timeline, and credit you if you want credit.
- Please allow a reasonable window to ship a fix before public disclosure. If an issue is already public or being exploited, say so in the first message so we can shorten that window.

## Out of scope

- Provider account eligibility, subscription terms or rate limits; those are operator decisions documented in [docs/providers.md](docs/providers.md), not vulnerabilities in Hangar.
- Vulnerabilities in an upstream provider, host OS, systemd, GitHub or a reverse proxy; report those to the relevant vendor.
- Deliberately wide binds (`server.bind: ":8080"`) or missing consumer keys on a network-reachable listener; those are documented, warned at boot and chosen by the operator.
- Denial of service caused solely by unlimited consumer keys or a provider outage.

## Hardening references

Trust boundaries, TLS termination, gateway header handling, key storage, backups and secret rotation are in [docs/security.md](docs/security.md). Installer and updater SHA-256 verification are in [docs/operations.md](docs/operations.md).
