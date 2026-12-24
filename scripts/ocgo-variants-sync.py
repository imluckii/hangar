#!/usr/bin/env python3
"""Sync panel-visible OpenCode Go reasoning variants and catalog limits without rewriting JSONC.

Only the variants and the limit of existing visible relay models are changed. The
limit (context/output tokens) comes from the models.dev catalog: an entry with no
limit, or a stale one, gets the catalog's, because opencode otherwise compacts on
its fallback window (measured 2026-12-25: deepseek-v4.1-flash auto-compacted at
170k tokens while the catalog published 1,000,000); an entry whose catalog row has
no limit is left alone. Missing visible
models require --add-missing. Every other byte stays as written, other providers
included, with one exception: --prune-hidden deletes the relay entries whose
model hangar hides (hidden catalog rows plus models.hidden entries, qualified
"opencode-go/<id>" or bare "<id>"). Without the flag such entries are only
reported in one warning line. The relay whitelist must follow what hangar
exposes right now, never a stale snapshot: a hidden model left in the whitelist
is a dead entry that answers 404 forever. --dry-run names the ids it would
remove and writes nothing.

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
import sys
import urllib.request

TOKEN = re.compile(r'\s+|//[^\n]*|/\*[\s\S]*?\*/|"(?:\\.|[^"\\])*"|[^\s{}\[\]:,]+|[{}\[\]:,]')

RELAY = 'opencode-go-relay'  # provider block in the opencode config
SOURCE = 'opencode-go'       # hangar's provider id behind the relay
USER_AGENT = 'curl/8.5.0'    # models.dev 403s urllib's default agent; every fetch looks like a normal client

class Document:
    """Small JSONC parser retaining object member value spans for surgical edits."""
    def __init__(self, text):
        self.text = text
        self.tokens = [(m[0], m.start(), m.end()) for m in TOKEN.finditer(text)
                       if not m[0].isspace() and not m[0].startswith(('//', '/*'))]
        self.i = 0
        self.spans = {}
        self.members = {}  # object path -> [(key, key start, end of the comma after it or None)]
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
                    key = json.loads(self.tokens[self.i][0])
                    key_start = self.tokens[self.i][1]
                    self.i += 1
                    if key in obj: raise ValueError('Duplicate key: ' + key)
                    if self.tokens[self.i][0] != ':': raise ValueError('Expected colon')
                    self.i += 1
                    obj[key] = self.parse(path + (key,))
                    self.members.setdefault(path, []).append(
                        (key, key_start, self.tokens[self.i][2] if self.tokens[self.i][0] == ',' else None))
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


def remove_members(doc, path, keys):
    """Spans that delete object members, each taking the comma after it.

    A member goes with the whitespace before its key and the comma after its
    value; the comma before it stays and serves the next kept member. That
    keeps comments between members in place and never lands a comma at the
    end of a line comment. A run that closes the object has no comma after
    it and takes the one before the run instead.
    """
    cuts = []
    floor = doc.spans[path][0]
    members = doc.members[path]
    for i, (key, start, comma) in enumerate(members):
        if key not in keys: continue
        while start > floor + 1 and doc.text[start-1].isspace(): start -= 1
        cuts.append((start, doc.spans[path + (key,)][1], ''))
        if comma is None and i:
            first = i
            while first and members[first-1][0] in keys: first -= 1
            comma = members[first-1][2] if first else None
        if comma is not None: cuts.append((comma-1, comma, ''))
    return cuts


def fetch(url, headers=None):
    req = urllib.request.Request(url, headers={'User-Agent': USER_AGENT, **(headers or {})})
    with urllib.request.urlopen(req, timeout=40) as response:
        return json.load(response)


def _strip_comment(text):
    quote = None
    for i, ch in enumerate(text):
        if quote:
            if ch == quote: quote = None
        elif ch in '\'"': quote = ch
        elif ch == '#' and (i == 0 or text[i-1].isspace()): return text[:i]
    return text


def _scalar(text):
    """One YAML scalar: trailing comment and quotes removed."""
    return _strip_comment(text).strip().strip('\'"')


def hidden_entries(text):
    """models.hidden entries from hangar's config.yaml, without a YAML library.

    Reads the block list the panel writes and the flow list a hand edit may
    use. Any other layout beside `models:` raises instead of reading as
    "nothing hidden".
    """
    lines = text.splitlines()
    for n, line in enumerate(lines):
        if line.startswith('models:'): break
    else:
        return []
    inline = _strip_comment(line[len('models:'):]).strip()
    if inline.startswith('{'):  # models: {hidden: [a, b]}
        found = re.fullmatch(r'\{\s*(?:\bhidden:\s*\[([^\]]*)\]\s*)?\}', inline)
        if not found: raise ValueError('Unsupported models layout in hangar config')
        return _items(found[1] or '')
    if inline: raise ValueError('Unsupported models layout in hangar config')
    for i in range(n+1, len(lines)):
        line = lines[i]
        if not _strip_comment(line).strip(): continue
        if not line[0].isspace(): return []
        m = re.match(r'(\s+)hidden:(.*)$', line)
        if not m: continue
        rest = _strip_comment(m[2]).strip()
        if rest.startswith('['):  # hidden: [a, b]
            found = re.fullmatch(r'\[([^\]]*)\]', rest)
            if not found: raise ValueError('Unsupported models.hidden layout in hangar config')
            return _items(found[1])
        if rest: raise ValueError('Unsupported models.hidden layout in hangar config')
        return _sequence(lines, i+1, len(m[1]))
    return []


def _items(body):
    return [item for item in map(_scalar, body.split(',')) if item]


def _sequence(lines, n, indent):
    """Block list items from line n on, at or below the key's indentation."""
    items = []
    for line in lines[n:]:
        if not _strip_comment(line).strip(): continue
        m = re.match(r'(\s*)-(?:\s+(.*))?$', line)
        if not m or len(m[1]) < indent: break
        item = _scalar(m[2] or '')
        if item: items.append(item)
    return items


def hidden_ids(panel, entries):
    """Ids hangar hides for the relay's provider: hidden catalog rows plus
    hidden entries, qualified "opencode-go/<id>" or bare "<id>"."""
    ids = {m['id'] for m in panel['models'] if m['provider'] == SOURCE and not m['visible']}
    for entry in list(entries) + list(panel.get('unknown_hidden') or []):  # hangar sends null when empty
        provider, sep, mid = entry.partition('/')
        if sep and provider and mid:
            if provider == SOURCE: ids.add(mid)
        else:
            ids.add(entry)
    return ids


def variants(mid, model):
    if model.get('reasoning') is False:
        return {}, 'reasoning:false; no explicit variants'
    if 'deepseek-v4' in mid:
        # The relay block speaks the Responses face. OpenCode Go "portable-routes"
        # a Responses request for this chat-only catalog model to chat and there
        # REFUSES chat_template_kwargs with a 400 ("requires a native Responses
        # target; portable routing requires the full conversation in input").
        # It surfaced once opencode 2.6.1 began putting variant keys on the wire
        # (2026-12-17); chat_template_kwargs still works on /v1/chat/completions.
        # reasoning.effort is accepted and honoured on the Responses face
        # (none -> zero reasoning tokens), so use the same shape as the other
        # effort models. Deliberately prefer none over the catalog's low.
        return {effort: {'reasoningEffort': effort} for effort in ('none', 'high', 'max')}, (
            'responses-face reasoningEffort; none over catalog low')
    options = model.get('reasoning_options', [])
    if not options:
        return {}, 'native uh(model, []) => []; explicit empty map suppresses generic injection'
    # Validated default zen-go effort path and OpenAI effort overrides.
    if mid.startswith(('muse-spark-', 'crouton-')):
        efforts = next((o['values'] for o in options if o['type'] == 'effort'), None)
        if efforts:
            return {e: {'reasoningEffort': e} for e in efforts}, 'catalog efforts, native plain reasoningEffort'
    raise ValueError('Unreviewed wire family for visible model: ' + mid)


def limits(model):
    """Catalog context/output limit for a relay entry, or None when the catalog publishes none."""
    limit = model.get('limit') or {}
    context, output = limit.get('context'), limit.get('output')
    if not isinstance(context, int) or context <= 0:
        return None
    block = {'context': context}
    if isinstance(output, int) and output > 0:
        block['output'] = output
    return block


def sync(path, panel, catalog, add_missing=False, dry_run=False, prune_hidden=False, hidden=frozenset()):
    original = path.read_text()
    root = ('provider', RELAY, 'models')
    doc = Document(original)
    stale = sorted(mid for mid in doc.value['provider'][RELAY]['models'] if mid in hidden)
    if stale and not prune_hidden:
        print('warning: hidden in hangar but still whitelisted in %s (rerun with --prune-hidden): %s'
              % (RELAY, ', '.join(stale)), file=sys.stderr)
    base = original
    if stale and prune_hidden:
        for a, b, _ in sorted(remove_members(doc, root, stale), reverse=True):
            base = base[:a]+base[b:]
        print('%s: %s' % ('would prune (dry-run)' if dry_run else 'prune', ', '.join(stale)))
        doc = Document(base)  # later spans are relative to the pruned text; kept bytes never move
    models = doc.value['provider'][RELAY]['models']
    visible = sorted(m['id'] for m in panel['models']
                     if m['provider'] == SOURCE and m['visible'])
    expected = copy.deepcopy(doc.value)
    target = expected['provider'][RELAY]['models']
    changes = []
    additions = {}
    summary = {}
    for mid in visible:
        if prune_hidden and mid in hidden: continue  # a conflicting id is hidden: never re-add it
        source = catalog['opencode-go']['models'].get(mid)
        if source is None:
            # The Go catalog rotates faster than models.dev; a visible id with no
            # catalog row has nothing to sync from, so its entry stays as written.
            summary[mid] = {'skipped': 'visible in hangar, absent from the catalog; entry left as written'}
            continue
        fields = {}
        try:
            block, reason = variants(mid, source)
        except ValueError as e:
            # An unreviewed wire family keeps its written variants (the gate exists so
            # no reasoning shape is guessed), but the catalog limit does not depend
            # on the wire shape, so it still syncs.
            if mid not in models:
                summary[mid] = {'skipped': '%s; not added' % e}
                continue
            summary[mid] = {'variants': list(models[mid].get('variants', {})),
                            'source': '%s; variants left as written' % e}
        else:
            fields['variants'] = block
            summary[mid] = {'variants': list(block), 'source': reason}
        limit = limits(source)
        if limit:
            fields['limit'] = limit
            summary[mid]['limit'] = limit
        if mid not in models:
            if not add_missing: raise ValueError('Missing visible model (use --add-missing): ' + mid)
            entry = {'name': source['name']}
            if source.get('cost'): entry['cost'] = source['cost']
            entry.update(fields)
            additions[mid] = entry
            target[mid] = entry
            continue
        old = models[mid]
        for field, wanted in fields.items():
            if old.get(field) == wanted: continue
            target[mid][field] = wanted
            key = root + (mid, field)
            rendered = json.dumps(wanted, indent=2)
            if key in doc.spans:
                a, b = doc.spans[key]
                indent = re.match(r'[ \t]*', base[base.rfind('\n', 0, a)+1:a])[0]
                changes.append((a, b, rendered.replace('\n', '\n'+indent)))
            else:
                changes.append(insert_members(doc, root + (mid,), {field: wanted}))
    if additions:
        changes.append(insert_members(doc, root, additions))
    updated = base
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
    print(json.dumps({'changed': updated != original, 'dry_run': dry_run,
                      'pruned': stale if prune_hidden else [],
                      'hidden_present': [] if prune_hidden else stale,
                      'models': summary}, indent=2))
    return summary


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('config', type=Path)
    p.add_argument('--panel-json', type=Path, help='Previously fetched trusted admin response')
    p.add_argument('--panel-url', default='http://127.0.0.1:8080/api/admin/models')
    p.add_argument('--hangar-config', type=Path,
                   help='hangar config.yaml, read for the gateway secret and models.hidden (default /root/hangar/config.yaml)')
    p.add_argument('--catalog-json', type=Path, help='Explicit fresh catalog snapshot (offline/reproducible rollout)')
    p.add_argument('--catalog-url', default='https://models.dev/api.json')
    p.add_argument('--add-missing', action='store_true')
    p.add_argument('--prune-hidden', action='store_true',
                   help='Delete relay entries whose model hangar hides (hidden panel rows, models.hidden '
                        '"opencode-go/<id>" and bare "<id>"); without it they are only reported')
    p.add_argument('--dry-run', action='store_true', help='Report, naming the ids --prune-hidden would remove; write nothing')
    a = p.parse_args()
    hangar = a.hangar_config or Path('/root/hangar/config.yaml')
    if a.panel_json: panel = json.loads(a.panel_json.read_text())
    else:
        secret = re.search(r'gateway_secret:\s*([0-9a-f]+)', hangar.read_text())[1]
        panel = fetch(a.panel_url, {'X-Hangar-Trust': secret})
    catalog = json.loads(a.catalog_json.read_text()) if a.catalog_json else fetch(a.catalog_url)
    if hangar.exists(): entries = hidden_entries(hangar.read_text())
    elif a.hangar_config: p.error('cannot read hangar config: %s' % hangar)
    else: entries = []  # no hangar on this box: the panel response is the only hidden source
    sync(a.config, panel, catalog, a.add_missing, a.dry_run, a.prune_hidden, hidden_ids(panel, entries))

if __name__ == '__main__':
    main()
