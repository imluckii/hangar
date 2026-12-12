# Releasing

A release is cut from exactly one clean, stable tag. Pushing the tag is the
only publish path: CI re-runs the checks for that SHA, builds the assets,
verifies architecture and version, and attaches exactly the expected files to
a GitHub release. There is no manual upload step.

## Preconditions

Before a release:

1. **Owner decisions are recorded**: licence, rights holder and year, the
   provider eligibility matrix, and the visibility scope (private invited
   pilot first). The current release decisions are Apache-2.0, `imluckii`,
   2026, and a private pilot.
2. **GitHub private vulnerability reporting is enabled** before the
   repository or any release becomes public. `SECURITY.md` points at
   `/security/advisories/new`; verify the form works.
3. **The reachable history is audited** with the path gate (below) for every
   ref you intend to publish. A passing build does not authorize a public
   visibility change.
4. **Main is green** on the exact candidate SHA. The release workflow calls
   the shared checks as a required job, so a tag cannot publish a commit whose
   checks did not pass for that same SHA.

## Versioning

- Stable release tags match `^v[0-9]+\.[0-9]+\.[0-9]+$`.
- The first candidate from approved main is `v1.1.0` if that tag is free.
- The tag is the version: `make release` derives the tag and the
  seven-character commit from Git and refuses an untagged tree, a dirty tree,
  or a substituted `VERSION`.
- Dev builds may use `git describe`; they are not release assets.
- Never move or reuse a published tag. A bad release gets a new patch tag.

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

The shared workflow (`.github/workflows/checks.yml`) runs `make test vet`,
`npm --prefix web ci`, `npm --prefix web test` and `make build-web` with
read-only permissions. The release workflow calls that same workflow for the
tagged SHA.

## 2. Audit the publishable refs

`scripts/check-release-paths.sh` walks every commit reachable from the refs
you name. It fails on runtime credential paths (`config.yaml` and its backup
or temp siblings, `data/`, `.work/`, dot-secret files, `*.local.yaml`) and on
credential-shaped file content (private keys and long-lived API key formats).
It prints only the ref and path, never the matched value.

```sh
sh scripts/check-release-paths.sh HEAD
sh scripts/check-release-paths.sh refs/heads/main
sh scripts/check-release-paths.sh --selftest
```

Name each ref explicitly. The script refuses all-ref arguments, wildcards and
`--all`/`--mirror`/`--tags`. If checkpoint refs, `refs/stash` or reflog-backed
refs exist, name them too, or publish from a fresh clone containing only
approved source refs. Rewriting or deleting those refs is an operator
decision, not something this script does.

Publish by explicit ref:

```sh
git push origin refs/heads/main
```

Never `git push --all`, `--mirror`, `--tags` or a wildcard refspec: the gate
cannot vouch for refs you did not name.

## 3. Verify the notice and licence artifacts

`THIRD-PARTY.md` is the shipped notice inventory and is embedded in the
binary. `hangar notices` prints it byte for byte; `LICENSE` and `NOTICE` are
embedded too.

```sh
go run ./cmd/hangar notices | cmp - THIRD-PARTY.md
cmp LICENSE /usr/share/common-licenses/Apache-2.0
head -5 NOTICE
```

`LICENSE` must be the unmodified Apache License 2.0 text. The project
copyright (`Hangar`, `imluckii`, 2026) lives in `NOTICE`. `THIRD-PARTY.md`
lists every linked Go module, every panel dependency that contributes
JavaScript or CSS to the shipped SPA, and the Funnel Sans and Spline Sans
Mono SIL OFL texts. Reconcile it against the actual graphs before tagging:

```sh
GOFLAGS=-p=2 GOOS=linux GOARCH=amd64 go list -deps -json ./cmd/hangar
GOFLAGS=-p=2 GOOS=linux GOARCH=arm64 go list -deps -json ./cmd/hangar
npm --prefix web ci && npm --prefix web run build
```

The embedded panel must be the real Vite build, not the placeholder. The
release workflow builds it through `make release`.

## 4. Tag and publish

```sh
git switch main
git pull --ff-only
git tag -a v1.1.0 -m "Hangar v1.1.0"
git push origin v1.1.0
```

Pushing `v*` starts `.github/workflows/release.yml`:

1. **checks**: the shared Go and panel checks for the exact SHA;
2. **assets**: asserts a stable tag on that commit, requires the release
   files, builds both Linux architectures with `make release`, checks the ELF
   machine type, runs `version` natively on amd64 and under QEMU on arm64,
   then copies the payload files and hashes them;
3. **publish**: checks out the tagged commit's `docs/release-notes/<tag>.md`,
   downloads the verified bundle, checks that exactly the expected files are
   present and that the sums verify, then creates the GitHub release with that
   file as its body.

The release must contain exactly these files:

| File | Meaning |
|---|---|
| `hangar_vX.Y.Z_linux_amd64` | static engine binary for x86-64 |
| `hangar_vX.Y.Z_linux_arm64` | static engine binary for arm64 |
| `install.sh` | the installer shipped with that exact version |
| `LICENSE` | Apache License 2.0 text |
| `NOTICE` | project copyright and pointer to third-party notices |
| `THIRD-PARTY.md` | full third-party inventory and licence texts |
| `sha256sums` | SHA-256 for each payload file |

All payload files are hashed together. A missing or empty file fails the
asset job, and the publish job fails closed. The checksum verifies that the
bytes came from that release origin; it does not identify the publisher.
Detached signatures and provenance are a later item.

## 5. Verify the published release

```sh
TAG=v1.1.0
gh release view "$TAG" --repo imluckii/hangar
gh release download "$TAG" --repo imluckii/hangar \
  --pattern install.sh --pattern LICENSE --pattern NOTICE \
  --pattern THIRD-PARTY.md --pattern sha256sums
sha256sum -c --ignore-missing sha256sums
sh install.sh --version "$TAG" --dry-run
```

Check that the tag, commit, both architectures, `version` output, installer,
licence and notices all came from the same SHA. On a private repository these
commands need authorized GitHub access; anonymous downloads are tested only
after the visibility decision allows them.

## 6. Exercise the artifacts on disposable hosts

On a clean Linux systemd amd64 host (and an arm64 host where available):

```sh
sh install.sh --version v1.1.0 --dry-run
sudo env GITHUB_TOKEN="$(gh auth token)" sh install.sh --version v1.1.0
sudo hangar status
sudo hangar status --health-url-only
sudo -u hangar -H hangar login --config /var/lib/hangar/config.yaml codex
```

Use a fake or independently authorized upstream, never a production account
for a smoke test. Confirm:

- the service runs as `hangar:hangar`; `/var/lib/hangar` is `0700` and the
  config `0600`;
- the panel is reachable over the SSH tunnel, password setup works, and the
  first scoped consumer key serves the expected catalog;
- `sudo hangar logs 50`, `hangar logs -f`, `-p warning` and `--since` read
  the journal without a shell invocation;
- a non-default-port install reports the correct tunnel and `hangar status`
  URL;
- a non-`FORCE` rerun preserves config byte for byte, and `FORCE=1` backs up
  the unit before replacing it;
- a private `hangar update` with a genuine asset succeeds; a forced bad
  checksum or failed health check keeps/restores the old binary and exits
  nonzero;
- `sudo hangar uninstall --yes` keeps state, and `--purge` is explicit.

## 7. Release notes

Write `docs/release-notes/<tag>.md` for every release. The assets job refuses
to build without it and the publish job uses it verbatim as the release body,
so nothing auto-generated ships.

Keep it short and plain: what Hangar is, what it does, and what changed in
this tag. Name any migration a reader must do, and say that the built-in
providers are opt-in and that connecting a subscription account is the
operator's own decision under the provider's terms.

Do not promise shared subscription access, credential sharing or a use that
the upstream terms do not permit.

## If something fails after publication

Do not retag or replace the assets on an existing release. Fix forward with a
new patch tag, and use the release notes to say what was wrong. For a leaked
credential or a security issue, follow [SECURITY.md](../SECURITY.md) and
rotate the affected secret before writing a public note.
