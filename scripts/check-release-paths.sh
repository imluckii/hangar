#!/bin/sh
# check-release-paths.sh - release gate that keeps runtime credentials out of Git.
#
# For each ref you name (default: HEAD) the script walks every commit reachable
# from that ref and fails when:
#
#   1. a reachable tree contains a runtime credential path (config.yaml and its
#      backup/temp siblings, data/, .work/, dot-secret files, *.local.yaml), or
#   2. file content in that ancestry matches a provider credential shape
#      (private-key blocks and long-lived API key formats).
#
# Output names only the audited ref and the offending path. Matched values are
# never printed, so the report is safe to paste into an issue. Review the
# positive ref list and the redacted result at the exact candidate SHA before a
# release.
#
# Publishing workflow: audit only the refs you intend to publish, then push by
# ref (`git push origin refs/heads/main`) or publish from a fresh clone that
# contains only approved source refs. Never `git push --all`, `--mirror`,
# `--tags` or a wildcard refspec: this check refuses all-ref arguments and
# cannot vouch for refs you did not name.
#
# During incident review, name checkpoint refs, refs/stash and any reflog-backed
# ref explicitly so their ancestry is audited too. Rewriting or deleting those
# refs is an operator decision, not this script's.
#
# Usage:
#   sh scripts/check-release-paths.sh [REF...]
#   sh scripts/check-release-paths.sh --selftest
#
# Exit status: 0 clean, 1 findings, 2 usage or repository error.

set -u

LC_ALL=C
export LC_ALL

usage() {
	cat <<'EOF'
usage: sh scripts/check-release-paths.sh [REF...]
       sh scripts/check-release-paths.sh --selftest

Audit the ancestry of each explicit ref (default HEAD) for runtime credential
paths and credential-shaped file content. Findings print the ref and path only.

Publish only the refs you audited, by ref or from a clean clone:
  git push origin refs/heads/main
Never use --all, --mirror, --tags or wildcard refspecs.

--selftest builds a throwaway fixture repository under .work/ and proves both
the failing (private ref with a canary) and passing (clean release ref) cases.
EOF
}

die() {
	printf 'check-release-paths: %s\n' "$1" >&2
	exit 2
}

# Runtime paths that must never appear in release ancestry.
unsafe_path() {
	case "$1" in
	config.yaml|config.yaml.bak|config.yaml.tmp-*|\
	.config.yaml.tmp-*|.config.yaml.bak.tmp-*|\
	data/*|.work/*)
		return 0
		;;
	esac
	case "${1##*/}" in
	.admin-secret|.fleet-key|.usage-source-key|.zen-key|\
	.opencode-*|*.local.yaml)
		return 0
		;;
	esac
	return 1
}

resolve_ref() {
	# Prints the commit SHA for a ref, or returns 1.
	git -C "$1" -c core.quotePath=false rev-parse --verify --quiet "$2^{commit}" 2>/dev/null
}

# collect_ref REPO REF: append findings and an audit line to the run files.
collect_ref() {
	_repo=$1
	_ref=$2
	_sha=$(resolve_ref "$_repo" "$_ref") || {
		printf 'check-release-paths: unknown ref: %s\n' "$_ref" >&2
		return 2
	}
	_n=$((n + 1))
	n=$_n
	_objects="$tmp/objects.$_n"
	_hits="$tmp/hits.$_n"
	_blobs="$tmp/blobs.$_n"

	git -C "$_repo" -c core.quotePath=false rev-list --objects "$_sha" >"$_objects" 2>/dev/null || {
		printf 'check-release-paths: cannot walk ref: %s\n' "$_ref" >&2
		return 2
	}

	# History path check: every path any reachable commit touched. `git log`
	# lists a path once per commit, unlike rev-list --objects which dedupes
	# blobs (identical runtime files would otherwise hide all but one path).
	git -C "$_repo" -c core.quotePath=false log --format= --name-only "$_sha" 2>/dev/null |
		while IFS= read -r _path; do
			[ -n "$_path" ] || continue
			if unsafe_path "$_path"; then
				printf 'FAIL ref=%s path=%s reason=runtime-path\n' "$_ref" "$_path"
			fi
		done >>"$findings"

	# Content check: scan each unique reachable blob once.
	awk 'NF >= 2 { print $1 }' "$_objects" |
		git -C "$_repo" cat-file --batch-check='%(objecttype) %(objectname)' 2>/dev/null |
		awk '$1 == "blob" { print $2 }' | sort -u >"$_blobs"
	git -C "$_repo" cat-file --batch <"$_blobs" 2>/dev/null | awk -f "$scan_awk" >"$_hits"

	if [ -s "$_hits" ]; then
		# hits: "<blob-id> <rule>"; objects: "<blob-id> <path>".
		awk 'NR == FNR { hit[$1] = 1; next }
			{
				oid = $1
				p = $0
				sub(/^[^ ]+ /, "", p)
				if (oid in hit) print (p == "" ? "<unknown>" : p)
			}' "$_hits" "$_objects" |
			sort -u |
			while IFS= read -r _path; do
				printf 'FAIL ref=%s path=%s reason=secret-content\n' "$_ref" "$_path"
			done >>"$findings"
	fi

	printf '%s %s\n' "$_ref" "$_sha" >>"$audited"
	return 0
}

write_scan_awk() {
	cat >"$1" <<'AWK'
# Scans a `git cat-file --batch` stream. Prints "<blob-id> <rule>" per hit and
# never prints the matched text. Uses only POSIX ERE features (no intervals).
function tokenlen(s, start,   rest, k) {
	rest = substr(s, start)
	k = 0
	while (k < length(rest) && substr(rest, k + 1, 1) ~ /[A-Za-z0-9_+\/=.-]/) k++
	return k
}
function scanfor(line, prefix, minlen,   s, i) {
	s = line
	while ((i = index(s, prefix)) > 0) {
		if (tokenlen(s, i + length(prefix)) >= minlen) return 1
		s = substr(s, i + length(prefix))
	}
	return 0
}
function scanupper(line, prefix, minlen,   s, i, rest, k) {
	s = line
	while ((i = index(s, prefix)) > 0) {
		rest = substr(s, i + length(prefix))
		k = 0
		while (k < length(rest) && substr(rest, k + 1, 1) ~ /[0-9A-Z]/) k++
		if (k >= minlen) return 1
		s = substr(s, i + length(prefix))
	}
	return 0
}
/^[0-9a-f][0-9a-f]* blob [0-9]+$/ { id = $1; next }
{
	rule = ""
	if ($0 ~ /^[ \t]*-----BEGIN / && index($0, "PRIVATE KEY-----")) rule = "private-key"
	else if (scanfor($0, "sk-ant-", 20)) rule = "anthropic-key"
	else if (scanfor($0, "sk-", 32)) rule = "openai-key"
	else if (scanfor($0, "xai-", 20)) rule = "xai-key"
	else if (scanfor($0, "ghp_", 30) || scanfor($0, "gho_", 30) || scanfor($0, "ghu_", 30) || scanfor($0, "ghs_", 30) || scanfor($0, "ghr_", 30)) rule = "github-token"
	else if (scanfor($0, "glpat-", 20)) rule = "gitlab-token"
	else if (scanfor($0, "sk_live_", 20)) rule = "stripe-key"
	else if (scanupper($0, "AKIA", 16)) rule = "aws-access-key"
	else if (scanfor($0, "AIza", 30)) rule = "google-api-key"
	if (rule != "") print id, rule
}
AWK
}

run_checks() {
	# run_checks REPO REF...: fills $findings/$audited, returns 2 on setup error.
	_repo=$1
	shift
	: >"$findings"
	: >"$audited"
	for _ref in "$@"; do
		collect_ref "$_repo" "$_ref" || return 2
	done
	return 0
}

selftest() {
	_root=$(git rev-parse --show-toplevel 2>/dev/null) ||
		die "selftest needs a git checkout"
	[ -f "$_root/.gitignore" ] || die "selftest needs .gitignore in $_root"
	mkdir -p "$_root/.work" || die "cannot create $_root/.work"
	fixture=$(mktemp -d "$_root/.work/check-release-paths.XXXXXX") ||
		die "cannot create fixture under .work"

	canary='CANARY_SECRET_VALUE_9f3c2b'
	fakekey='sk-'"$canary"'abcdefghijklmnopqrstuvwx'

	git -C "$fixture" init -q || die "fixture git init failed"
	git -C "$fixture" config user.email release-check@example.invalid
	git -C "$fixture" config user.name "release check"
	git -C "$fixture" config commit.gpgsign false
	cp "$_root/.gitignore" "$fixture/.gitignore"
	mkdir -p "$fixture/docs"
	printf 'release fixture\n' >"$fixture/docs/readme.md"
	git -C "$fixture" add .gitignore docs/readme.md
	git -C "$fixture" commit -qm "fixture base"
	git -C "$fixture" branch -M release

	# 1. The real ignore rules cover every runtime shape.
	for _p in config.yaml config.yaml.bak config.yaml.tmp-canary \
		.config.yaml.tmp-canary .config.yaml.bak.tmp-canary \
		data/state.json .work/scratch .admin-secret .local.yaml; do
		git -C "$fixture" check-ignore -q "$_p" ||
			die "selftest: .gitignore does not ignore $_p"
	done

	# 2. A committed canary on a private ref fails, with path and ref only.
	git -C "$fixture" checkout -q -b private-canary
	printf '%s\n' "$canary" >"$fixture/config.yaml.bak"
	mkdir -p "$fixture/data"
	printf '%s-data\n' "$canary" >"$fixture/data/state.json"
	printf 'credential note %s\n' "$fakekey" >"$fixture/notes.txt"
	git -C "$fixture" add -f config.yaml.bak data/state.json
	git -C "$fixture" add notes.txt
	git -C "$fixture" commit -qm "fixture canary"

	run_checks "$fixture" private-canary || die "selftest: private ref walk failed"
	grep -q '^FAIL ref=private-canary path=config.yaml.bak reason=runtime-path$' "$findings" ||
		die "selftest: private must fail on config.yaml.bak"
	grep -q '^FAIL ref=private-canary path=data/state.json reason=runtime-path$' "$findings" ||
		die "selftest: private must fail on data/state.json"
	grep -q '^FAIL ref=private-canary path=notes.txt reason=secret-content$' "$findings" ||
		die "selftest: private must fail on credential content"
	if grep -q "$canary" "$findings"; then
		die "selftest: output leaked the canary value"
	fi

	# 3. A fresh checkpoint on the clean ref skips ignored runtime files.
	git -C "$fixture" checkout -q release
	printf '%s\n' "$canary" >"$fixture/config.yaml.bak"
	mkdir -p "$fixture/data"
	printf '%s-data\n' "$canary" >"$fixture/data/state.json"
	printf '%s\n' "$canary" >"$fixture/.admin-secret"
	printf 'checkpoint\n' >"$fixture/docs/checkpoint.md"
	git -C "$fixture" add .gitignore docs/readme.md docs/checkpoint.md
	git -C "$fixture" commit -qm "fixture checkpoint"
	if git -C "$fixture" ls-files | grep -Eq '^(config\.yaml\.bak|data/state\.json|\.admin-secret)$'; then
		die "selftest: ignored runtime file entered the checkpoint tree"
	fi
	run_checks "$fixture" release || die "selftest: clean ref walk failed"
	if [ -s "$findings" ]; then
		die "selftest: clean release ref reported findings"
	fi

	printf 'selftest: ok (private ref fails, clean ref passes, canary redacted)\n'
}

# --- main -------------------------------------------------------------------

tmp=$(mktemp -d "${TMPDIR:-/tmp}/check-release-paths.XXXXXX") ||
	die "cannot create temp directory"
fixture=""
cleanup() {
	[ -n "${fixture:-}" ] && rm -rf "$fixture"
	rm -rf "$tmp"
}
trap cleanup EXIT HUP INT TERM

findings="$tmp/findings"
audited="$tmp/audited"
scan_awk="$tmp/secret-scan.awk"
write_scan_awk "$scan_awk"
n=0

mode=check
while [ $# -gt 0 ]; do
	case "$1" in
	--selftest) mode=selftest; shift ;;
	-h | --help | help) usage; exit 0 ;;
	--) shift; break ;;
	-*) die "unknown option: $1 (pass explicit refs, never all-ref flags)" ;;
	*) break ;;
	esac
done

if [ "$mode" = selftest ]; then
	[ $# -eq 0 ] || die "--selftest takes no refs"
	selftest
	exit 0
fi

[ $# -eq 0 ] && set -- HEAD

for _ref in "$@"; do
	case "$_ref" in
	-*) die "refusing option-like ref: $_ref" ;;
	*'*'* | *'?'* | *'['*) die "refusing wildcard refspec: $_ref (name each audited ref)" ;;
	*' '* | *'	'*) die "refusing ref with whitespace: $_ref" ;;
	esac
done

repo=$(git rev-parse --show-toplevel 2>/dev/null) ||
	die "not inside a git checkout"

run_checks "$repo" "$@" || exit 2

if [ -s "$findings" ]; then
	sort -u "$findings"
	printf 'check-release-paths: FAIL, release refs carry runtime credentials\n' >&2
	exit 1
fi

while IFS=' ' read -r _ref _sha; do
	[ -n "$_ref" ] || continue
	printf 'ok ref=%s sha=%s\n' "$_ref" "$_sha"
done <"$audited"

exit 0
