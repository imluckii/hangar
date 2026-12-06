# Security policy

## Supported versions

Security fixes are provided for the current stable release line. At the first
candidate the supported line is `v1.1.x`; older tags are not supported once a
newer stable tag exists. A fix is released as a new patch tag.

The supported scope is the engine (`cmd/hangar`, `internal/*`), the embedded
panel (`web/`) and the release tooling (`install.sh`, `scripts/`, the CI
workflows) at a tag published from this repository.

## Reporting a vulnerability

Use GitHub private vulnerability reporting:

<https://github.com/imluckii/hangar/security/advisories/new>

Private vulnerability reporting must be enabled in the repository settings
before the repository or any release is published. If the form is unavailable
for an invited build, use the private channel through which the invitation
was sent; do not open a public issue.

Please do not put credentials, tokens, password hashes, provider auth files,
`config.yaml`, usage database contents or production host details in a public
issue, commit or pull request. A hash of a credential is still credential
material.

Include, where you can:

- the affected tag or commit and the operating system/architecture;
- whether the engine is reachable directly or through a TLS proxy;
- reproduction steps with synthetic values;
- the impact you believe the issue has.

## What to expect

- We aim to acknowledge a report within 7 days.
- We will confirm the affected versions, agree a disclosure timeline privately
  with the reporter, and credit the reporter if they want credit.
- Please give us a reasonable window to ship a fix before public disclosure.
  If a report is already public or being exploited, say so in the first
  message so we can shorten that window.

## Out of scope for this policy

- Provider account eligibility, subscription terms or rate limits. Those are
  contract and operator decisions documented in `docs/providers.md`; they are
  not vulnerabilities in Hangar's code.
- Vulnerabilities in a provider's upstream service, the host operating system,
  systemd, GitHub or a reverse proxy. Report those to the relevant vendor.
- A deliberately wide bind (`server.bind: ":8080"`) or a missing consumer key
  on a network-reachable listener. That is documented, warned at boot, and is
  an operator configuration decision.
- Denial of service caused solely by an operator handing out unlimited keys or
  by a provider's own outage.

## Hardening references

The trust boundary, TLS termination, gateway header handling, key storage,
backup and rotation guidance are in [docs/security.md](docs/security.md). The
installer and updater verify SHA-256 before replacing a binary; see
[docs/releasing.md](docs/releasing.md).
