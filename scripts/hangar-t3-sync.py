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
are hidden, nothing outside Hangar's blocks is shown (except passed-through
prefixes), and under a block with a loaded catalog only the served ids
show. modelOrder and every other setting are untouched; an unchanged run
writes nothing.

Run it whenever t3 is about to list models (the opencode wrapper runs it
before every spawn):

    HANGAR_URL=https://hangar.host HANGAR_KEY_FILE=/root/hangar/.opencode-box \
        python3 hangar-t3-sync.py

HANGAR_URL / the key default to the first opencode provider block that
carries a baseURL and apiKey. T3_SETTINGS overrides the settings path and
T3_CACHE_DIR the model-cache directory (defaults: /root/.t3/userdata and
its sibling /root/.t3/caches - t3's own layout).
"""
import json
import os
import re
import sys
import urllib.request

SETTINGS = os.environ.get("T3_SETTINGS", "/root/.t3/userdata/settings.json")
CACHE_DIR = os.environ.get("T3_CACHE_DIR") or os.path.join(
    os.path.dirname(os.path.dirname(SETTINGS)), "caches")
PATH = "/v1/t3-model-preferences"


def strip_jsonc(text):
    out = []
    i = 0
    n = len(text)
    in_str = False
    while i < n:
        c = text[i]
        if in_str:
            out.append(c)
            if c == "\\" and i + 1 < n:
                out.append(text[i + 1])
                i += 2
                continue
            if c == '"':
                in_str = False
            i += 1
            continue
        if c == '"':
            in_str = True
            out.append(c)
            i += 1
            continue
        if c == "/" and i + 1 < n and text[i + 1] == "/":
            while i < n and text[i] != "\n":
                i += 1
            continue
        if c == "/" and i + 1 < n and text[i + 1] == "*":
            j = text.find("*/", i + 2)
            i = n if j < 0 else j + 2
            continue
        out.append(c)
        i += 1
    return "".join(out)


def hangar_from_opencode():
    """Return (baseURL, apiKey) of the first opencode provider block that has both."""
    candidates = [os.environ.get("OC_CONFIG", ""),
                  "/root/.config/opencode/opencode.jsonc",
                  "/root/.config/opencode/opencode.json"]
    for path in candidates:
        if not path or not os.path.isfile(path):
            continue
        try:
            cfg = json.loads(strip_jsonc(open(path).read()), strict=False)
        except Exception:
            continue
        for block in (cfg.get("provider") or {}).values():
            options = (block or {}).get("options") or {}
            if options.get("baseURL") and options.get("apiKey"):
                return options["baseURL"], options["apiKey"]
    return None, None


def listed(driver):
    """The slugs t3's cache says an instance lists, or None when unknown."""
    try:
        cache = json.load(open(os.path.join(CACHE_DIR, driver + ".json")))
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
        elif block.get("allowed") is None:
            pass  # catalog not loaded: the hidden list already said its part
        elif slug[len(block["prefix"]):] not in block["allowed"]:
            out.append(slug)
    return sorted(set(out))


def main():
    base = os.environ.get("HANGAR_URL")
    key = os.environ.get("HANGAR_KEY")
    key_file = os.environ.get("HANGAR_KEY_FILE")
    if not key and key_file and os.path.isfile(key_file):
        key = open(key_file).read().strip()
    if not base or not key:
        found_base, found_key = hangar_from_opencode()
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
    if not os.path.isfile(SETTINGS):
        print("no t3 settings at %s; nothing to do" % SETTINGS)
        return
    settings = json.loads(open(SETTINGS).read())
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
