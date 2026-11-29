#!/usr/bin/env python3
"""Mirror Hangar's model visibility into a T3 Code server's settings.json.

Hangar hides models in t3 natively through
providerModelPreferences.<instance>.hiddenModels, which t3 hot-reloads into
its model picker with no restart. Hangar writes that file itself on the
machine it runs on; this script is for the t3 machines that only reach
hangar through the API. It pulls the same per-driver payload from
GET /v1/t3-model-preferences and applies it with the same rule hangar's
local sync uses: under the owned slug prefixes hangar is the truth, the
user's own hides elsewhere stay, and modelOrder plus every other setting
are untouched. An unchanged run writes nothing.

Run it whenever t3 is about to list models (the opencode wrapper runs it
before every spawn):

    HANGAR_URL=https://hangar.host HANGAR_KEY_FILE=/root/hangar/.opencode-box \
        python3 hangar-t3-sync.py

HANGAR_URL / the key default to the first opencode provider block that
carries a baseURL and apiKey. T3_SETTINGS overrides the settings path
(default /root/.t3/userdata/settings.json).
"""
import json
import os
import re
import sys
import urllib.request

SETTINGS = os.environ.get("T3_SETTINGS", "/root/.t3/userdata/settings.json")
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


def apply(current, want):
    """Same rule as hangar's applyT3Hidden."""
    hidden = list(want.get("hidden") or [])
    prefixes = list(want.get("owned_prefixes") or [])
    if not prefixes:
        return hidden
    keep = [s for s in current if not any(s.startswith(p) for p in prefixes)]
    return sorted(set(keep + hidden))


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
        headers={"Authorization": "Bearer " + key, "User-Agent": "hangar-t3-sync/2.0"})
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
        w = want.get((inst or {}).get("driver"))
        if not w:
            continue
        record = prefs.get(instance_id) or {}
        current = [s for s in (record.get("hiddenModels") or []) if isinstance(s, str)]
        nxt = apply(current, w)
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
