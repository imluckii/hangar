#!/usr/bin/env python3
"""Mirror Hangar's model visibility into a T3 Code server's settings.json.

With a t3 settings path configured, Hangar owns those instances: the picker
shows exactly what Hangar serves, and everything else the CLIs list (a
catalog provider opencode grows keyless, a CLI's built-in fallback list, a
models.dev leftover) is hidden. Two kinds of block are left alone instead:
those named in Hangar's t3.opencode_passthrough, and those the operator
wired into this machine's OpenCode config themselves (a block carrying an
npm package or an options.baseURL that disabled_providers does not switch
off), because a provider the operator installed on purpose is not a leak.
Every hide outside Hangar's blocks is reported per block. Hangar writes the
file itself on the machine it runs on; this script is for the t3 machines
that only reach Hangar through the API. It pulls the same per-driver payload
from GET /v1/t3-model-preferences, reads what t3 has discovered for each
instance (t3's own model caches), and applies the same rule: hidden ids are
hidden and nothing outside Hangar's blocks is shown (except passed-through
prefixes). Under Hangar's own blocks only the hidden list decides - a cached
catalog is one account's view and never is. modelOrder and every other
setting are untouched; an unchanged run writes nothing.

Run it whenever t3 is about to list models (the opencode wrapper runs it
before every spawn):

    HANGAR_URL=https://hangar.host HANGAR_KEY_FILE=/root/hangar/.opencode-box \
        python3 hangar-t3-sync.py

HANGAR_URL / the key default to the first opencode provider block that
carries a baseURL and apiKey. T3_SETTINGS overrides the settings path and
T3_CACHE_DIR the model-cache directory (defaults: /root/.t3/userdata and
its sibling /root/.t3/caches - t3's own layout).

Pass --opencode-config PATH or set OPENCODE_CONFIG to also reconcile the
static model maps of Hangar's existing OpenCode provider blocks, with the
rules Hangar's own sync applies: every visible row added, every hidden row
removed, and a plain entry that is in neither the fresh catalog nor the
hidden list (a hand-placed row, or one the upstream rotated out) removed -
or, under a block OpenCode merges with models.dev by id, marked
status: deprecated in place, since deleting it would un-hide the
models.dev model. An entry carrying status or disabled is never touched.
"""
import argparse
import json
import os
from pathlib import Path
import re
import stat
import sys
import tempfile
import urllib.request

SETTINGS = os.environ.get("T3_SETTINGS", "/root/.t3/userdata/settings.json")
CACHE_DIR = os.environ.get("T3_CACHE_DIR") or os.path.join(
    os.path.dirname(os.path.dirname(SETTINGS)), "caches")
PATH = "/v1/t3-model-preferences"

TOKEN = re.compile(r'[ \t\r\n]+|//[^\r\n]*|/\*[\s\S]*?\*/|"(?:\\.|[^"\\])*"|[{}\[\]:,]'
                   r'|-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?|true|false|null')
MODEL_FIELDS = ("name", "limit", "cost", "tool_call", "temperature", "reasoning", "variants")


class Document:
    """Track JSONC token spans for surgical edits, as in ocgo-variants-sync.py."""

    def __init__(self, text):
        self.text = text
        self.tokens = []
        self.spans = {}
        self.members = {}
        pos = 1 if text.startswith("\ufeff") else 0
        for token in TOKEN.finditer(text, pos):
            if token.start() != pos:
                raise ValueError("invalid JSONC token at offset %d" % pos)
            pos = token.end()
            if not token[0].isspace() and not token[0].startswith("/"):
                self.tokens.append((token[0], token.start(), pos))
        if pos != len(text):
            raise ValueError("invalid JSONC token at offset %d" % pos)
        self.index = 0
        try:
            self.value = self.parse(())
        except IndexError as exc:
            raise ValueError("unexpected end of JSONC") from exc
        if self.index != len(self.tokens):
            raise ValueError("trailing JSONC tokens")

    def parse(self, path):
        token, start, end = self.tokens[self.index]
        self.index += 1
        if token in ("{", "["):
            result = {} if token == "{" else []
            close = "}" if token == "{" else "]"
            while self.tokens[self.index][0] != close:
                if token == "{":
                    key_token, key_start, _ = self.tokens[self.index]
                    if not key_token.startswith('"'):
                        raise ValueError("expected JSONC object key")
                    key = json.loads(key_token)
                    if key in result:
                        raise ValueError("duplicate JSONC key at offset %d" % key_start)
                    if self.tokens[self.index + 1][0] != ":":
                        raise ValueError("expected JSONC colon")
                    self.index += 2
                    result[key] = self.parse(path + (key,))
                    comma = self.tokens[self.index]
                    self.members.setdefault(path, []).append(
                        (key, key_start, comma[1] if comma[0] == "," else None))
                else:
                    result.append(self.parse(path + (len(result),)))
                if self.tokens[self.index][0] != ",":
                    break
                self.index += 1
            if self.tokens[self.index][0] != close:
                raise ValueError("expected JSONC closing delimiter")
            end = self.tokens[self.index][2]
            self.index += 1
        else:
            result = json.loads(token)
        self.spans[path] = (start, end)
        return result

    def remove_members(self, path, keys):
        edits = []
        floor = self.spans[path][0]
        members = self.members.get(path, [])
        for i, (key, start, comma) in enumerate(members):
            if key not in keys:
                continue
            while start > floor + 1 and self.text[start - 1] in " \t\r\n":
                start -= 1
            edits.append((start, self.spans[path + (key,)][1], ""))
            if comma is None:
                first = i
                while first > 0 and members[first - 1][0] in keys:
                    first -= 1
                comma = members[first - 1][2] if first else None
            if comma is not None:
                edits.append((comma, comma + 1, ""))
        return edits

    def insert_members(self, path, fields):
        start, end = self.spans[path]
        close_at = end - 1
        members = self.members.get(path, [])
        last_end = start + 1
        trailing = False
        if members:
            key, _, comma = members[-1]
            trailing = comma is not None
            last_end = comma + 1 if trailing else self.spans[path + (key,)][1]
        needs_comma = bool(members) and not trailing
        edits = []
        if needs_comma and last_end != close_at:
            edits.append((last_end, last_end, ","))

        line_start = self.text.rfind("\n", 0, close_at) + 1
        indent = self.text[line_start:close_at]
        if line_start >= last_end and not indent.strip(" \t"):
            unit = "\t" if "\t" in indent else "  "
            for _, member_start, _ in members:
                member_line = self.text.rfind("\n", 0, member_start) + 1
                prefix = self.text[member_line:member_start]
                if prefix.startswith(indent) and len(prefix) > len(indent) and not prefix.strip(" \t"):
                    unit = prefix[len(indent):]
                    break
            lines = json.dumps(fields, indent=unit, ensure_ascii=False).split("\n")[1:-1]
            content = "\n".join(indent + line for line in lines)
            newline = "\r\n" if self.text[line_start - 2:line_start] == "\r\n" else "\n"
            replacement = (content + ("," if trailing else "") + "\n").replace("\n", newline)
            edits.append((line_start, line_start, replacement))
        else:
            content = json.dumps(fields, separators=(",", ":"), ensure_ascii=False)[1:-1]
            if needs_comma and last_end == close_at:
                content = "," + content
            edits.append((close_at, close_at, content + ("," if trailing else "")))
        return edits


def apply_edits(text, edits):
    for start, end, replacement in sorted(edits, reverse=True):
        text = text[:start] + replacement + text[end:]
    return text


def plain(entry):
    """An entry Hangar may edit: no status or disabled marker on it."""
    return isinstance(entry, dict) and "status" not in entry and "disabled" not in entry


def edit_opencode_models(original, want):
    text = original
    doc = Document(text)
    changes, missing = [], []
    for block in want.get("blocks", []):
        name = block["prefix"].removesuffix("/")
        providers = doc.value.get("provider") if isinstance(doc.value, dict) else None
        if not isinstance(providers, dict) or name not in providers:
            missing.append(name)
            continue
        existing = providers[name]
        # Older Hangar versions do not supply a writable catalog.
        if block.get("catalog_unavailable") or not isinstance(block.get("models"), list):
            continue
        if not isinstance(existing, dict) or not isinstance(existing.get("models", {}), dict):
            continue
        models = existing.get("models", {})
        hidden = set(block["hidden"])
        # Same rule as Hangar's editOpencodeModels: hidden plain entries go,
        # and so does a stray - a plain entry in neither the fresh catalog
        # nor the hidden list - unless the block is models.dev-backed, where
        # it is deprecated in place instead. No catalog in the payload (an
        # older Hangar), an empty one, or one account's view among several
        # (catalog_partial) judges nothing.
        remove = {mid for mid, entry in models.items() if mid in hidden and plain(entry)}
        strays = []
        catalog = block.get("catalog")
        if block.get("catalog_partial"):
            catalog = None
        if catalog:
            for mid, entry in sorted(models.items()):
                if mid not in catalog and mid not in hidden and plain(entry):
                    strays.append(mid)
                    if not block.get("models_dev_backed"):
                        remove.add(mid)
        deprecated = [mid for mid in strays if block.get("models_dev_backed")]
        not_in_catalog = sorted(remove - hidden)
        add = {}
        for model in sorted(block["models"], key=lambda model: model["id"]):
            mid = model["id"]
            if mid and mid not in hidden and mid not in models:
                add[mid] = {field: model[field] for field in MODEL_FIELDS if field in model}
        # The block's map is hangar's, so an entry's limit follows the window
        # the payload resolved for its row: an entry written before a window
        # was known gains one, and one that drifted is brought back. A row
        # with no known window leaves its entry alone.
        sized, size_edits = [], []
        for model in block["models"]:
            mid, limit = model["id"], model.get("limit") or {}
            entry = models.get(mid)
            if not limit.get("context") or mid in hidden or not plain(entry):
                continue
            current = entry.get("limit")
            if current is not None and not isinstance(current, dict):
                continue  # a non-object limit belongs to the operator
            root = ("provider", name, "models", mid)
            if current is None:
                edits = doc.insert_members(root, {"limit": {k: v for k, v in limit.items() if k in ("context", "output")}})
            else:
                limit_path = root + ("limit",)
                edits, absent = [], {}
                for key in ("context", "output"):
                    if key not in limit:
                        continue
                    if key not in current:
                        absent[key] = limit[key]
                    elif current[key] != limit[key]:
                        a, b = doc.spans[limit_path + (key,)]
                        edits.append((a, b, json.dumps(limit[key])))
                if absent:
                    edits += doc.insert_members(limit_path, absent)
            if edits:
                size_edits += edits
                sized.append(mid)
        if size_edits:
            text = apply_edits(text, size_edits)
            doc = Document(text)
        root = ("provider", name)
        if deprecated:
            edits = []
            for mid in deprecated:
                edits += doc.insert_members(root + ("models", mid), {"status": "deprecated"})
            text = apply_edits(text, edits)
            doc = Document(text)
        remove = sorted(remove)
        if remove:
            text = apply_edits(text, doc.remove_members(root + ("models",), remove))
            doc = Document(text)
        if add:
            path, fields = (root + ("models",), add) if "models" in existing else (root, {"models": add})
            text = apply_edits(text, doc.insert_members(path, fields))
            doc = Document(text)
        if add or remove or deprecated or sized:
            changes.append({"block": name, "added": sorted(add), "removed": sorted(remove),
                            "removed_not_in_catalog": not_in_catalog, "deprecated": deprecated,
                            "sized": sorted(sized), "strays": strays})
    return text, changes, missing


def sync_opencode(path, want):
    original = path.read_bytes()
    text, changes, missing = edit_opencode_models(original.decode("utf-8"), want)
    for name in missing:
        print("opencode models sync skipped: provider block missing reason=api block=%s" % name)
    updated = text.encode("utf-8")
    if updated == original:
        return
    mode = stat.S_IMODE(path.stat().st_mode)
    tmp = tempfile.NamedTemporaryFile(dir=path.parent, prefix="." + path.name + ".hangar-", delete=False)
    try:
        with tmp:
            tmp.write(updated)
            tmp.flush()
            os.fchmod(tmp.fileno(), mode)
        os.replace(tmp.name, path)
    finally:
        Path(tmp.name).unlink(missing_ok=True)
    for change in changes:
        line = "opencode models synced reason=api block=%s added=%s removed=%s" % (
            change["block"], change["added"], change["removed"])
        for field in ("removed_not_in_catalog", "deprecated", "sized"):
            if change[field]:
                line += " %s=%s" % (field, change[field])
        print(line)


def config_candidates(opencode_config=None):
    """OpenCode config paths to try, the operator's own first."""
    return [os.environ.get("OC_CONFIG", ""), opencode_config,
            "/root/.config/opencode/opencode.jsonc",
            "/root/.config/opencode/opencode.json"]


def hangar_from_opencode(opencode_config=None):
    """Return (baseURL, apiKey) of the first opencode provider block that has both."""
    for path in config_candidates(opencode_config):
        if not path or not os.path.isfile(path):
            continue
        try:
            cfg = Document(Path(path).read_bytes().decode("utf-8")).value
        except (OSError, ValueError):
            continue
        if not isinstance(cfg, dict):
            continue
        for block in (cfg.get("provider") or {}).values():
            options = (block or {}).get("options") or {}
            if options.get("baseURL") and options.get("apiKey"):
                return options["baseURL"], options["apiKey"]
    return None, None


def wired_blocks(opencode_config=None):
    """Provider blocks the operator wired into this machine's OpenCode config:
    an npm package or an options.baseURL, not switched off by
    disabled_providers. Same rule as Hangar's opencodePassthroughBlocks; a
    block that only curates model entries carries no wiring. The first
    readable config decides; an unreadable list of disabled providers
    trusts nothing."""
    for path in config_candidates(opencode_config):
        if not path or not os.path.isfile(path):
            continue
        try:
            cfg = Document(Path(path).read_bytes().decode("utf-8")).value
        except (OSError, ValueError):
            return set()
        if not isinstance(cfg, dict):
            return set()
        disabled = cfg.get("disabled_providers") or []
        if not isinstance(disabled, list):
            return set()
        wired = set()
        for name, block in (cfg.get("provider") or {}).items():
            if name in disabled or not isinstance(block, dict):
                continue
            if str(block.get("npm") or "").strip() or str((block.get("options") or {}).get("baseURL") or "").strip():
                wired.add(name)
        return wired
    return set()


def listed(driver):
    """The slugs t3's cache says an instance lists, or None when unknown."""
    try:
        with open(os.path.join(CACHE_DIR, driver + ".json")) as f:
            cache = json.load(f)
    except Exception:
        return None
    if cache.get("status") != "ready":
        return None
    slugs = [m.get("slug") for m in (cache.get("models") or []) if m.get("slug")]
    return slugs or None


def block_for(want, slug):
    for block in want["blocks"]:
        if block["prefix"] == "" or slug.startswith(block["prefix"]):
            return block, True
    return None, False


def prefix_of(slug):
    return slug.split("/", 1)[0] + "/" if "/" in slug else ""


def hidden_for(want, listed_slugs, current, passthrough=None):
    """Same rule as hangar's computeT3Hidden / applyT3HiddenFallback.
    passthrough defaults to the payload's own list (the configured blocks)."""
    passthrough = set(want.get("passthrough") or []) if passthrough is None else set(passthrough)
    out = [b["prefix"] + i for b in want["blocks"] for i in (b.get("hidden") or [])]
    if listed_slugs is None:
        # Fallback: t3's cache is unreadable, so keep whatever was decided
        # about blocks hangar does not front and only apply its hidden ids.
        # A passed-through block is a standing verdict, not a guess: its
        # slugs are never hidden here either.
        if len(want["blocks"]) == 1 and want["blocks"][0]["prefix"] == "":
            return list(want["blocks"][0].get("hidden") or [])
        keep = []
        for slug in current:
            block, fronted = block_for(want, slug)
            if fronted:
                if slug[len(block["prefix"]):] in (block.get("hidden") or []):
                    keep.append(slug)
            elif prefix_of(slug) not in passthrough:
                keep.append(slug)
        return sorted(set(out + keep))
    for slug in listed_slugs:
        block, fronted = block_for(want, slug)
        if not fronted:
            if prefix_of(slug) not in passthrough:
                out.append(slug)
        # under a Hangar block only the hidden list decides
    return sorted(set(out))


def unmanaged_hidden(want, slugs, passthrough):
    """Slugs hidden outside hangar's blocks, counted per block."""
    counts = {}
    for slug in slugs:
        _, fronted = block_for(want, slug)
        prefix = prefix_of(slug)
        if not fronted and prefix and prefix not in passthrough:
            counts[prefix[:-1]] = counts.get(prefix[:-1], 0) + 1
    return counts


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--opencode-config", default=os.environ.get("OPENCODE_CONFIG"),
                        help="also sync the OpenCode JSON or JSONC config at PATH", metavar="PATH")
    args = parser.parse_args(argv)
    base = os.environ.get("HANGAR_URL")
    key = os.environ.get("HANGAR_KEY")
    key_file = os.environ.get("HANGAR_KEY_FILE")
    if not key and key_file and os.path.isfile(key_file):
        key = Path(key_file).read_text().strip()
    if not base or not key:
        found_base, found_key = hangar_from_opencode(args.opencode_config)
        base = base or found_base
        key = key or found_key
    if not base or not key:
        print("no hangar url/key found; nothing to do")
        return
    base = re.sub(r"/v1/?$", "", base.rstrip("/"))
    req = urllib.request.Request(
        base + PATH,
        headers={"Authorization": "Bearer " + key, "User-Agent": "hangar-t3-sync/3.0"})
    with urllib.request.urlopen(req, timeout=25) as r:
        want = (json.load(r) or {}).get("instances") or {}
    sync_settings(want, wired_blocks(args.opencode_config))
    if args.opencode_config:
        sync_opencode(Path(args.opencode_config), want.get("opencode", {}))


def sync_settings(want, wired=frozenset()):
    if not os.path.isfile(SETTINGS):
        print("no t3 settings at %s; nothing to do" % SETTINGS)
        return
    settings = json.loads(Path(SETTINGS).read_text())
    instances = settings.get("providerInstances") or {}
    prefs = settings.get("providerModelPreferences") or {}
    changed = []
    for instance_id, inst in instances.items():
        driver = (inst or {}).get("driver")
        w = want.get(driver)
        if not w:
            continue
        # Blocks the operator wired here are passed through like the ones
        # hangar's config names; the ones hangar fronts are managed instead.
        managed = {b["prefix"].removesuffix("/") for b in w["blocks"]}
        passthrough = set(w.get("passthrough") or []) | {b + "/" for b in wired - managed}
        record = prefs.get(instance_id) or {}
        current = [s for s in (record.get("hiddenModels") or []) if isinstance(s, str)]
        nxt = hidden_for(w, listed(driver), current, passthrough)
        if len(current) == len(nxt) and sorted(current) == sorted(nxt):
            continue
        if driver == "opencode":
            # Every hide outside hangar's blocks is said out loud, per block.
            before = unmanaged_hidden(w, current, passthrough)
            for block, n in sorted(unmanaged_hidden(w, nxt, passthrough).items()):
                if n and n != before.get(block, 0):
                    print("t3 picker: hid %d slugs under unmanaged block %s" % (n, block))
        record["hiddenModels"] = nxt
        record.setdefault("modelOrder", [])
        prefs[instance_id] = record
        changed.append("%s: %d hidden" % (instance_id, len(nxt)))
    if changed:
        settings["providerModelPreferences"] = prefs
        tmp = SETTINGS + ".hangar-tmp"
        with open(tmp, "w") as f:
            f.write(json.dumps(settings, indent=2) + "\n")
        os.replace(tmp, SETTINGS)
    for line in changed:
        print(line)
    print("done: %d instance(s) changed; hangar manages %d driver(s)" % (len(changed), len(want)))


if __name__ == "__main__":
    sys.exit(main())
