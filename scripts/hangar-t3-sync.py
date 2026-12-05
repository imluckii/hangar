#!/usr/bin/env python3
"""Mirror Hangar's model visibility into a T3 Code server's settings.json.

With a t3 settings path configured, Hangar owns those instances: the picker
shows exactly what Hangar serves, and everything else the CLIs list (a
catalog provider opencode grows, a CLI's built-in fallback list, a
models.dev leftover) is hidden. Hangar writes that file itself on the
machine it runs on; this script is for the t3 machines that only reach
Hangar through the API. It pulls the same per-driver payload from
GET /v1/t3-model-preferences, reads what t3 has discovered for each
instance (t3's own model caches), and applies the same rule: hidden ids
are hidden and nothing outside Hangar's blocks is shown (except
passed-through prefixes). Under Hangar's own blocks only the hidden list
decides - a cached catalog is one account's view and never is. modelOrder
and every other setting are untouched; an unchanged run writes nothing.

Run it whenever t3 is about to list models (the opencode wrapper runs it
before every spawn):

    HANGAR_URL=https://hangar.host HANGAR_KEY_FILE=/root/hangar/.opencode-box \
        python3 hangar-t3-sync.py

HANGAR_URL / the key default to the first opencode provider block that
carries a baseURL and apiKey. T3_SETTINGS overrides the settings path and
T3_CACHE_DIR the model-cache directory (defaults: /root/.t3/userdata and
its sibling /root/.t3/caches - t3's own layout).

Pass --opencode-config PATH or set OPENCODE_CONFIG to also reconcile the
static model maps of Hangar's existing OpenCode provider blocks.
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
        remove = sorted(mid for mid, entry in models.items()
                        if mid in hidden and isinstance(entry, dict)
                        and "status" not in entry and "disabled" not in entry)
        add = {}
        for model in sorted(block["models"], key=lambda model: model["id"]):
            mid = model["id"]
            if mid and mid not in hidden and mid not in models:
                add[mid] = {field: model[field] for field in MODEL_FIELDS if field in model}
        root = ("provider", name)
        if remove:
            text = apply_edits(text, doc.remove_members(root + ("models",), remove))
            doc = Document(text)
        if add:
            path, fields = (root + ("models",), add) if "models" in existing else (root, {"models": add})
            text = apply_edits(text, doc.insert_members(path, fields))
            doc = Document(text)
        if add or remove:
            changes.append((name, sorted(add), remove))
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
    for name, added, removed in changes:
        print("opencode models synced reason=api block=%s added=%s removed=%s" % (name, added, removed))


def hangar_from_opencode(opencode_config=None):
    """Return (baseURL, apiKey) of the first opencode provider block that has both."""
    candidates = [os.environ.get("OC_CONFIG", ""), opencode_config,
                  "/root/.config/opencode/opencode.jsonc",
                  "/root/.config/opencode/opencode.json"]
    for path in candidates:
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


def hidden_for(want, listed_slugs, current):
    """Same rule as hangar's computeT3Hidden / applyT3HiddenFallback."""
    out = [b["prefix"] + i for b in want["blocks"] for i in (b.get("hidden") or [])]
    if listed_slugs is None:
        # Fallback: t3's cache is unreadable, so keep whatever was decided
        # about blocks hangar does not front and only apply its hidden ids.
        if len(want["blocks"]) == 1 and want["blocks"][0]["prefix"] == "":
            return list(want["blocks"][0].get("hidden") or [])
        keep = []
        for slug in current:
            block, fronted = block_for(want, slug)
            if fronted:
                if slug[len(block["prefix"]):] in (block.get("hidden") or []):
                    keep.append(slug)
            else:
                keep.append(slug)
        return sorted(set(out + keep))
    for slug in listed_slugs:
        block, fronted = block_for(want, slug)
        if not fronted:
            if prefix_of(slug) not in (want.get("passthrough") or []):
                out.append(slug)
        # under a Hangar block only the hidden list decides
    return sorted(set(out))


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
    sync_settings(want)
    if args.opencode_config:
        sync_opencode(Path(args.opencode_config), want.get("opencode", {}))


def sync_settings(want):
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
        record = prefs.get(instance_id) or {}
        current = [s for s in (record.get("hiddenModels") or []) if isinstance(s, str)]
        nxt = hidden_for(w, listed(driver), current)
        if len(current) == len(nxt) and sorted(current) == sorted(nxt):
            continue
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
