# Releasing

For maintainers cutting, auditing and verifying a Hangar release.

A release is cut from one clean, stable tag. Pushing the tag is the only publish path: CI re-runs checks for that SHA, builds the assets, verifies architecture and version, and attaches the exact expected files to a GitHub release. There is no manual upload step.

## Preconditions

Before cutting a release:

1. **Owner decisions are recorded**: licence, rights holder, year, provider eligibility matrix and visibility scope (currently Apache-2.0, `imluckii`, 2026, public repository).
2. **GitHub private vulnerability reporting is enabled**: `SECURITY.md` points to `/security/advisories/new`; verify the form works.
3. **Reachable history is audited** with the path gate below for every ref to be published. A passing build does not authorize a visibility change.
4. **Main is green** on the exact candidate SHA. The release workflow runs the shared checks job on the tagged SHA before publishing.

## Versioning

- Stable release tags match `^v[0-9]+\.[0-9]+\.[0-9]+$`.
- Pick the next unused `vX.Y.Z` tag.
- `make release` derives the tag and seven-character commit from Git and refuses an untagged tree, a dirty tree or a substituted `VERSION`.
- Dev builds may use `git describe`; they are not release assets.
- Never move or reuse a published tag. Ship a new patch tag to fix a bad release.

## 1. Run the checks

```sh
export GOFLAGS=-p=2
go build ./...
go vet ./...
go test ./...
go test -race -p 1 ./internal/config ./internal/pool ./internal/provider/... ./internal/server ./cmd/hangar
npm --prefix web ci
npm --prefix web test
make build-web
```

`.github/workflows/checks.yml` runs `make test vet`, `npm --prefix web ci`, `npm --prefix web test` and `make build-web` with read-only permissions. The release workflow invokes it on the tagged SHA.

## 2. Audit the publishable refs

`scripts/check-release-paths.sh` walks every commit reachable from the refs you name. It fails on runtime credential paths (`config.yaml` and its backup/temp siblings, `data/`, `.work/`, dot-secret files, `*.local.yaml`) and credential-shaped content (private keys and long-lived API key formats). Output names only the ref and path, never the matched value.

```sh
sh scripts/check-release-paths.sh HEAD
sh scripts/check-release-paths.sh refs/heads/main
sh scripts/check-release-paths.sh --selftest
```

Name each ref explicitly; the script refuses wildcards and `--all`/`--mirror`/`--tags`. Include checkpoint refs, `refs/stash` or reflog-backed refs if they exist, or publish from a fresh clone holding only approved refs.

Push by explicit ref only:

```sh
git push origin refs/heads/main
```

Never use `git push --all`, `--mirror`, `--tags` or wildcard refspecs.

## 3. Verify the notice and licence artifacts

`THIRD-PARTY.md`, `LICENSE` and `NOTICE` are embedded in the binary; `hangar notices` prints `THIRD-PARTY.md` byte for byte.

```sh
go run ./cmd/hangar notices | cmp - THIRD-PARTY.md
cmp LICENSE /usr/share/common-licenses/Apache-2.0
head -5 NOTICE
```

`LICENSE` must be the unmodified Apache License 2.0 text, and `NOTICE` holds the project copyright (`Hangar`, `imluckii`, 2026). `THIRD-PARTY.md` lists every linked Go module, every panel dependency bundled into the SPA, and the Funnel Sans and Spline Sans Mono SIL OFL texts. Reconcile it against the actual dependency graphs before tagging:

```sh
GOFLAGS=-p=2 GOOS=linux GOARCH=amd64 go list -deps -json ./cmd/hangar
GOFLAGS=-p=2 GOOS=linux GOARCH=arm64 go list -deps -json ./cmd/hangar
npm --prefix web ci && npm --prefix web run build
```

The embedded panel must be the Vite build, not the placeholder. `make release` builds it automatically.

## 4. Tag and publish

```sh
git switch main
git pull --ff-only
git tag -a v1.2.0 -m "Hangar v1.2.0"
git push origin v1.2.0
```

Pushing `v*` triggers `.github/workflows/release.yml`:

1. **checks**: shared Go and panel checks for that exact SHA.
2. **assets**: verifies a stable tag on that commit, requires release files, cross-compiles both Linux binaries via `make release`, checks ELF machine types, runs `version` natively on amd64 and under QEMU on arm64, copies payload files and writes `sha256sums`.
3. **publish**: reads `docs/release-notes/<tag>.md` from the tagged commit, downloads and verifies the exact expected files and checksums, and creates the GitHub release using that file as its body.

The release must contain exactly these files:

| File | Meaning |
|---|---|
| `hangar_vX.Y.Z_linux_amd64` | static engine binary for x86-64 |
| `hangar_vX.Y.Z_linux_arm64` | static engine binary for arm64 |
| `install.sh` | installer shipped with that exact version |
| `LICENSE` | Apache License 2.0 text |
| `NOTICE` | project copyright and pointer to third-party notices |
| `THIRD-PARTY.md` | full third-party inventory and licence texts |
| `sha256sums` | SHA-256 digest for each payload file |

Missing or empty files fail the assets job, and publish fails closed. Checksums verify integrity against the release origin, not publisher identity; detached signatures and provenance are a later item.

## 5. Verify the published release

```sh
TAG=v1.2.0
gh release view "$TAG" --repo imluckii/hangar
gh release download "$TAG" --repo imluckii/hangar \
  --pattern install.sh --pattern LICENSE --pattern NOTICE \
  --pattern THIRD-PARTY.md --pattern sha256sums
sha256sum -c --ignore-missing sha256sums
sh install.sh --version "$TAG" --dry-run
```

Confirm that tag, commit, both architectures, `version` output, installer, licence and notices all came from the same SHA. Public releases download anonymously; private forks require authorized GitHub access.

## 6. Exercise the artifacts on disposable hosts

On a clean Linux systemd amd64 host (and arm64 where available):

```sh
sh install.sh --version v1.2.0 --dry-run
sudo sh install.sh --version v1.2.0
sudo hangar status
sudo hangar status --health-url-only
sudo -u hangar -H hangar login --config /var/lib/hangar/config.yaml codex
```

For a private fork, pass `env GITHUB_TOKEN="$(gh auth token)"` to `install.sh`. Use a fake or independently authorized upstream, never a production account, for smoke tests. Confirm:

- the service runs as `hangar:hangar`, `/var/lib/hangar` is `0700` and `config.yaml` is `0600`
- the panel is reachable over the SSH tunnel, password setup works, and a scoped consumer key serves the expected catalog
- `sudo hangar logs 50`, `hangar logs -f`, `-p warning` and `--since` read the journal without a shell invocation
- a non-default-port install reports the right SSH tunnel and `hangar status` URL
- a non-`FORCE` rerun preserves config byte for byte, and `FORCE=1` backs up the unit before replacing it
- `hangar update` with a genuine asset succeeds; a forced bad checksum or failed health check restores the old binary and exits nonzero
- `sudo hangar uninstall --yes` keeps state, and `--purge` removes it only when requested

## 7. Release notes

Write `docs/release-notes/<tag>.md` for every release. The assets job refuses to build without it, and publish uses it verbatim as the release body.

Keep it short and plain: what Hangar is, what changed in this tag, any migration needed, which built-in providers are on by default versus opt-in, and that connecting a subscription account is the operator's own decision under that provider's terms.

Never promise shared subscription access, credential sharing or any use upstream terms do not permit.

## If something fails after publication

Do not retag or replace assets on an existing release. Fix forward with a new patch tag and document what went wrong in its release notes. For a leaked credential or security issue, follow [SECURITY.md](../SECURITY.md) and rotate the affected secret before publishing any note.
