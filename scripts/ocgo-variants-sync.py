#!/usr/bin/env python3
"""Sync panel-visible OpenCode Go reasoning metadata without rewriting JSONC.

Only variants of existing visible relay models are changed. Missing visible models
require --add-missing; hidden models and all other config remain byte-for-byte.
Empty catalog reasoning_options produces an explicit empty variant map, matching
the native handler and preventing generic effort injection; no toggle is guessed.
No completion requests, service restarts, credentials in output, or third-party deps.
"""
import argparse
import copy
import datetime
import json
from pathlib import Path
import re
import shutil
import urllib.request

TOKEN = re.compile(r'\s+|//[^\n]*|/\*[\s\S]*?\*/|"(?:\\.|[^"\\])*"|[^\s{}\[\]:,]+|[{}\[\]:,]')

class Document:
    """Small JSONC parser retaining object member value spans for surgical edits."""
    def __init__(self, text):
        self.text = text
        self.tokens = [(m[0], m.start(), m.end()) for m in TOKEN.finditer(text)
                       if not m[0].isspace() and not m[0].startswith(('//', '/*'))]
        self.i = 0
        self.spans = {}
        self.value = self.parse(())
        if self.i != len(self.tokens):
            raise ValueError('Trailing JSONC tokens')

    def parse(self, path):
        token, start, end = self.tokens[self.i]
        self.i += 1
        if token in ('{', '['):
            obj = {} if token == '{' else []
            close = '}' if token == '{' else ']'
            while self.tokens[self.i][0] != close:
                if isinstance(obj, dict):
                    key = json.loads(self.tokens[self.i][0]); self.i += 1
                    if key in obj: raise ValueError('Duplicate key: ' + key)
                    if self.tokens[self.i][0] != ':': raise ValueError('Expected colon')
                    self.i += 1
                    obj[key] = self.parse(path + (key,))
                else:
                    obj.append(self.parse(path + (len(obj),)))
                if self.tokens[self.i][0] != ',': break
                self.i += 1
            if self.tokens[self.i][0] != close: raise ValueError('Unbalanced JSONC')
            end = self.tokens[self.i][2]; self.i += 1
            value = obj
        else:
            value = json.loads(token)
        self.spans[path] = (start, end)
        return value


def insert_members(doc, path, fields):
    """Append after the last token so commas stay attached to existing members."""
    a, b = doc.spans[path]
    previous = doc.tokens[next(i for i, t in enumerate(doc.tokens) if t[1] == b-1)-1]
    indent = re.match(r'[ \t]*', doc.text[doc.text.rfind('\n', 0, a)+1:a])[0]
    rendered = json.dumps(fields, indent=2)[1:-1].strip('\n')
    rendered = '\n'.join(indent + line for line in rendered.splitlines())
    separator = '' if previous[0] in ('{', ',') else ','
    return previous[2], previous[2], separator + '\n' + rendered + '\n' + indent


def fetch(url, headers=None):
    req = urllib.request.Request(url, headers=headers or {})
    with urllib.request.urlopen(req, timeout=40) as response:
        return json.load(response)


def variants(mid, model):
    if model.get('reasoning') is False:
        return {}, 'reasoning:false; no explicit variants'
    if 'deepseek-v4' in mid:
        # Legacy openai-compatible conversion TI moves unknown keys into request body.
        # Do NOT wrap chat_template_kwargs in body: body is a reserved settings key
        # and is silently ignored on the wire in 2.2.6.
        # Native zen-go nO family defaults; deliberately prefer none over catalog low.
        return {effort: {'chat_template_kwargs': (
            {'thinking': False} if effort == 'none' else
            {'thinking': True, 'reasoning_effort': effort})}
            for effort in ('none', 'high', 'max')}, 'native zen-go deepseek-v4 map'
    options = model.get('reasoning_options', [])
    if not options:
        return {}, 'native uh(model, []) => []; explicit empty map suppresses generic injection'
    # Validated default zen-go effort path and OpenAI effort overrides.
    if mid.startswith(('muse-spark-', 'crouton-')):
        efforts = next((o['values'] for o in options if o['type'] == 'effort'), None)
        if efforts:
            return {e: {'reasoningEffort': e} for e in efforts}, 'catalog efforts, native plain reasoningEffort'
    raise ValueError('Unreviewed wire family for visible model: ' + mid)


def sync(path, panel, catalog, add_missing=False, dry_run=False):
    original = path.read_text()
    doc = Document(original)
    root = ('provider', 'opencode-go-relay', 'models')
    models = doc.value['provider']['opencode-go-relay']['models']
    visible = sorted(m['id'] for m in panel['models']
                     if m['provider'] == 'opencode-go' and m['visible'])
    expected = copy.deepcopy(doc.value)
    target = expected['provider']['opencode-go-relay']['models']
    changes = []
    additions = {}
    summary = {}
    for mid in visible:
        source = catalog['opencode-go']['models'][mid]
        block, reason = variants(mid, source)
        summary[mid] = {'variants': list(block), 'source': reason}
        if mid not in models:
            if not add_missing: raise ValueError('Missing visible model (use --add-missing): ' + mid)
            entry = {'name': source['name']}
            if source.get('cost'): entry['cost'] = source['cost']
            entry['variants'] = block
            additions[mid] = entry
            target[mid] = entry
            continue
        old = models[mid]
        key = root + (mid, 'variants')
        if old.get('variants') == block: continue
        target[mid]['variants'] = block
        rendered = json.dumps(block, indent=2)
        if key in doc.spans:
            a, b = doc.spans[key]
            indent = re.match(r'[ \t]*', original[original.rfind('\n', 0, a)+1:a])[0]
            changes.append((a, b, rendered.replace('\n', '\n'+indent)))
        else:
            changes.append(insert_members(doc, root + (mid,), {'variants': block}))
    if additions:
        changes.append(insert_members(doc, root, additions))
    updated = original
    for a,b,text in sorted(changes, reverse=True): updated = updated[:a]+text+updated[b:]
    assert Document(updated).value == expected, 'Changes outside permitted model metadata'
    if updated != original and not dry_run:
        stamp = datetime.datetime.now(datetime.timezone.utc).strftime('%Y%m%dT%H%M%S.%fZ')
        backup = Path(str(path)+'.pre-variants-'+stamp)
        if path.read_text() != original:
            raise RuntimeError("Config changed during sync; refusing to overwrite concurrent edits")
        shutil.copy2(path, backup)
        # Keep inode/owner/permissions for file watchers, write only after full validation.
        path.write_text(updated)
        print('backup:', backup)
    print(json.dumps({'changed': updated != original, 'dry_run': dry_run, 'models': summary}, indent=2))
    return summary


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('config', type=Path)
    p.add_argument('--panel-json', type=Path, help='Previously fetched trusted admin response')
    p.add_argument('--panel-url', default='http://127.0.0.1:8080/api/admin/models')
    p.add_argument('--hangar-config', type=Path, default=Path('/root/hangar/config.yaml'))
    p.add_argument('--catalog-json', type=Path, help='Explicit fresh catalog snapshot (offline/reproducible rollout)')
    p.add_argument('--catalog-url', default='https://models.dev/api.json')
    p.add_argument('--add-missing', action='store_true')
    p.add_argument('--dry-run', action='store_true')
    a = p.parse_args()
    if a.panel_json: panel = json.loads(a.panel_json.read_text())
    else:
        secret = re.search(r'gateway_secret:\s*([0-9a-f]+)', a.hangar_config.read_text())[1]
        panel = fetch(a.panel_url, {'X-Hangar-Trust': secret})
    catalog = json.loads(a.catalog_json.read_text()) if a.catalog_json else fetch(a.catalog_url)
    sync(a.config, panel, catalog, a.add_missing, a.dry_run)

if __name__ == '__main__':
    main()
