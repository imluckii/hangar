"""Tests for scripts/ocgo-variants-sync.py (stdlib only, no network).

Run from the repo root with either:
  python3 -m unittest scripts/test_ocgo_variants_sync.py
  python3 -m unittest discover -s scripts -p 'test_*.py'
"""
import contextlib
import importlib.util
import io
import itertools
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location('ocgo_variants_sync', Path(__file__).with_name('ocgo-variants-sync.py'))
ocgo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ocgo)

GROQ = '''    "groq": {
      "models": {
        "llama-3.3-70b": { "name": "Llama 3.3 70B", "variants": {} }
      }
    },'''

RELAY_TAIL = '''      "name": "OpenCode Go",
      "npm": "@ai-sdk/openai-compatible",
      "options": {
        "apiKey": "{env:HANGAR_RELAY_KEY}",
        "baseURL": "http://127.0.0.1:8080/v1"
      }
    }'''

EMBER = '''        "muse-ember-1.0": {
          "cost": { "cache_read": 0, "cache_write": 0, "input": 0.5, "output": 2 },
          "name": "Muse Ember",
          "variants": { "high": { "reasoningEffort": "high" } }
        },
'''

FIXTURE = '''{
  "$schema": "https://opencode.ai/config.json",
  // comments must survive a sync untouched
  "provider": {
%s
    "opencode-go-relay": {
      "models": {
        "keep-visible": {
          "name": "Keep Visible",
          "variants": {}
        },
        // ember is hidden in the panel
%s        "zen-only": { "name": "Zen Only", "variants": {} },
        "bare-id": { "name": "Bare Id", "variants": {} },
        "shared-id": { "name": "Shared Id", "variants": {} } // hidden on codex only: stays
      },
%s
  }
}
''' % (GROQ, EMBER, RELAY_TAIL)

# Byte-for-byte FIXTURE minus the three hidden relay entries. The comment that
# sat above one of them stays, like every other byte outside the removed members.
PRUNED = FIXTURE.replace(EMBER, '').replace('''        "zen-only": { "name": "Zen Only", "variants": {} },
        "bare-id": { "name": "Bare Id", "variants": {} },
''', '')

STALE = ['bare-id', 'muse-ember-1.0', 'zen-only']

PANEL = {'models': [
    {'provider': 'opencode-go', 'id': 'keep-visible', 'visible': True},
    {'provider': 'opencode-go', 'id': 'muse-ember-1.0', 'visible': False},
    {'provider': 'opencode-go', 'id': 'zen-only', 'visible': False},
    {'provider': 'opencode-go', 'id': 'bare-id', 'visible': False},
    {'provider': 'opencode-go', 'id': 'shared-id', 'visible': True},
    {'provider': 'codex', 'id': 'shared-id', 'visible': False},  # another owner's row
], 'unknown_hidden': None}  # hangar sends null for an empty list

CATALOG = {'opencode-go': {'models': {
    'keep-visible': {'name': 'Keep Visible', 'reasoning': False},
    'shared-id': {'name': 'Shared Id', 'reasoning': False},
    'muse-ember-1.0': {'name': 'Muse Ember', 'reasoning': False},
}}}

HANGAR = '''server:
  bind: 127.0.0.1:8080
admin:
  auth_mode: gateway
  gateway_secret: 0123456789abcdef0123456789abcdef
# a models.hidden entry is "provider/model" (one owner's row) or a bare id (every provider)
models:
  hidden:
    - bare-id
    - codex/shared-id
    - opencode-go/zen-only
    - zai/glm-5.2
'''

ENTRIES = ['bare-id', 'codex/shared-id', 'opencode-go/zen-only', 'zai/glm-5.2']


def cut(text, keys, path=()):
    """Apply remove_members to a standalone document."""
    doc = ocgo.Document(text)
    for a, b, _ in sorted(ocgo.remove_members(doc, path, keys), reverse=True):
        text = text[:a]+text[b:]
    return text


def is_subsequence(small, big):
    """True when small is big with nothing but deletions."""
    position = iter(big)
    return all(any(ch == c for c in position) for ch in small)


def relay(text):
    return ocgo.Document(text).value['provider']['opencode-go-relay']['models']


class SyncTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = Path(tmp.name)
        self.config = self.dir/'opencode.jsonc'
        self.config.write_text(FIXTURE)

    def sync(self, panel=PANEL, catalog=CATALOG, entries=ENTRIES, **options):
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            ocgo.sync(self.config, panel, catalog, hidden=ocgo.hidden_ids(panel, entries), **options)
        return out.getvalue(), err.getvalue()

    def report(self, stdout):
        return json.loads(stdout[stdout.index('{'):])

    def backups(self):
        return sorted(self.dir.glob('*.pre-variants-*'))

    def test_prune_removes_only_hidden_relay_entries(self):
        stdout, stderr = self.sync(prune_hidden=True)
        self.assertEqual(self.config.read_text(), PRUNED)
        self.assertEqual(stderr, '')
        self.assertIn('prune: bare-id, muse-ember-1.0, zen-only\n', stdout)
        report = self.report(stdout)
        self.assertEqual((report['pruned'], report['changed'], report['dry_run']), (STALE, True, False))
        # other providers, their entries and every other byte are untouched
        self.assertIn(GROQ, self.config.read_text())
        self.assertIn(RELAY_TAIL, self.config.read_text())
        self.assertEqual(ocgo.Document(self.config.read_text()).value['provider']['groq']['models'],
                         {'llama-3.3-70b': {'name': 'Llama 3.3 70B', 'variants': {}}})
        self.assertEqual(sorted(relay(self.config.read_text())), ['keep-visible', 'shared-id'])
        self.assertTrue(is_subsequence(PRUNED, FIXTURE), 'prune must only delete bytes')
        self.assertEqual([b.read_text() for b in self.backups()], [FIXTURE])

    def test_dry_run_writes_nothing(self):
        before, stat = self.config.read_text(), self.config.stat()
        stdout, stderr = self.sync(prune_hidden=True, dry_run=True)
        self.assertEqual((self.config.read_text(), stderr), (before, ''))
        self.assertEqual(self.config.stat().st_mtime_ns, stat.st_mtime_ns)
        self.assertEqual(self.config.stat().st_ino, stat.st_ino)
        self.assertEqual(self.backups(), [])
        self.assertIn('would prune (dry-run): bare-id, muse-ember-1.0, zen-only\n', stdout)
        report = self.report(stdout)
        self.assertEqual((report['dry_run'], report['changed'], report['pruned']), (True, True, STALE))

    def test_warns_when_not_pruning(self):
        stdout, stderr = self.sync()
        self.assertEqual(self.config.read_text(), FIXTURE)
        self.assertEqual(self.backups(), [])
        warnings = [line for line in stderr.splitlines() if line]
        self.assertEqual(len(warnings), 1, 'exactly one warning line')
        self.assertTrue(warnings[0].startswith('warning:'), warnings[0])
        self.assertIn('--prune-hidden', warnings[0])
        for mid in STALE:
            self.assertIn(mid, warnings[0])
        self.assertNotIn('keep-visible', warnings[0])
        self.assertNotIn('shared-id', warnings[0])
        report = self.report(stdout)
        self.assertEqual((report['hidden_present'], report['pruned'], report['changed']), (STALE, [], False))

    def test_dry_run_without_prune_still_warns(self):
        stdout, stderr = self.sync(dry_run=True)
        self.assertEqual(self.config.read_text(), FIXTURE)
        self.assertTrue(stderr.startswith('warning:'))

    def test_no_warning_without_stale_entries(self):
        self.sync(prune_hidden=True)
        count = len(self.backups())
        stdout, stderr = self.sync(prune_hidden=True)  # nothing left to prune
        self.assertEqual(stderr, '')
        report = self.report(stdout)
        self.assertEqual((report['pruned'], report['changed']), ([], False))
        self.assertEqual(len(self.backups()), count)

    def test_limits_are_hangars_and_left_alone(self):
        # Hangar's relay sync owns every entry's limit (catalog, pin or learned
        # window); a second writer here would only be undone by its next run.
        catalog = {'opencode-go': {'models': {
            'keep-visible': {'name': 'Keep Visible', 'reasoning': False,
                             'limit': {'context': 1000000, 'output': 384000}},
            'shared-id': {'name': 'Shared Id', 'reasoning': False},
        }}}
        stdout, _ = self.sync(catalog=catalog, prune_hidden=True)
        models = relay(self.config.read_text())
        self.assertNotIn('limit', models['keep-visible'])
        self.assertNotIn('limit', models['shared-id'])
        self.assertIn('// comments must survive a sync untouched', self.config.read_text())
        self.assertNotIn('limit', self.report(stdout)['models']['keep-visible'])

    def test_stale_limit_is_left_to_hangar(self):
        catalog = {'opencode-go': {'models': {
            'keep-visible': {'name': 'Keep Visible', 'reasoning': False, 'limit': {'context': 262144}},
            'shared-id': {'name': 'Shared Id', 'reasoning': False},
        }}}
        self.config.write_text(FIXTURE.replace(
            '"keep-visible": {\n          "name": "Keep Visible",',
            '"keep-visible": {\n          "limit": { "context": 131072, "output": 32000 },\n          "name": "Keep Visible",'))
        self.sync(catalog=catalog, prune_hidden=True)
        self.assertEqual(relay(self.config.read_text())['keep-visible']['limit'], {'context': 131072, 'output': 32000})

    def test_entry_without_catalog_limit_is_untouched(self):
        catalog = {'opencode-go': {'models': {
            'keep-visible': {'name': 'Keep Visible', 'reasoning': False},  # no limit published
            'shared-id': {'name': 'Shared Id', 'reasoning': False},
        }}}
        self.config.write_text(FIXTURE.replace(
            '"keep-visible": {\n          "name": "Keep Visible",',
            '"keep-visible": {\n          "limit": { "context": 131072 },\n          "name": "Keep Visible",'))
        self.sync(catalog=catalog, prune_hidden=True)
        self.assertEqual(relay(self.config.read_text())['keep-visible']['limit'], {'context': 131072})

    def test_visible_model_absent_from_catalog_is_skipped(self):
        catalog = {'opencode-go': {'models': {
            'keep-visible': {'name': 'Keep Visible', 'reasoning': False},
        }}}  # shared-id is visible in the panel but the catalog rotated past it
        self.sync(prune_hidden=True)  # settle the hidden entries first, so only the skip is under test
        stdout, _ = self.sync(catalog=catalog, prune_hidden=True)
        self.assertFalse(self.report(stdout)['changed'])
        self.assertIn('skipped', self.report(stdout)['models']['shared-id'])
        self.assertEqual(relay(self.config.read_text())['shared-id'], {'name': 'Shared Id', 'variants': {}})

    def test_unreviewed_wire_family_keeps_variants_and_limit(self):
        catalog = {'opencode-go': {'models': {
            'keep-visible': {'name': 'Keep Visible', 'reasoning': False},
            'shared-id': {'name': 'Shared Id', 'reasoning_options': [{'type': 'effort', 'values': ['low']}],
                          'limit': {'context': 1000000, 'output': 131072}},  # not a reviewed family
        }}}
        self.sync(prune_hidden=True)
        stdout, _ = self.sync(catalog=catalog, prune_hidden=True)
        entry = relay(self.config.read_text())['shared-id']
        self.assertEqual(entry, {'name': 'Shared Id', 'variants': {}})  # as written, nothing guessed
        self.assertIn('variants left as written', self.report(stdout)['models']['shared-id']['source'])

    def test_conflicting_id_is_hidden_and_never_re_added(self):
        panel = json.loads(json.dumps(PANEL))
        panel['models'][1]['visible'] = True  # a stale panel snapshot still lists ember as visible
        entries = ENTRIES + ['opencode-go/muse-ember-1.0']  # while the config hides it
        stdout, stderr = self.sync(panel=panel, entries=entries)
        self.assertIn('muse-ember-1.0', stderr.splitlines()[0])  # reported, variants synced as before
        self.assertEqual(self.report(stdout)['hidden_present'], STALE)
        stdout, _ = self.sync(panel=panel, entries=entries, prune_hidden=True)
        self.assertEqual(self.report(stdout)['pruned'], STALE)
        self.assertEqual(self.config.read_text(), PRUNED)

    def test_panel_unknown_hidden_entries_count(self):
        # no hangar config on this box: unknown_hidden carries the config-hidden
        # ids that no longer match any catalog row
        panel = {'models': PANEL['models'][:1] + PANEL['models'][4:],  # only visible rows are listed
                 'unknown_hidden': ['opencode-go/gone-rotated', 'codex/other']}
        self.config.write_text(FIXTURE.replace('muse-ember-1.0', 'gone-rotated'))
        self.assertEqual(ocgo.hidden_ids(panel, []), {'gone-rotated'})
        stdout, _ = self.sync(panel=panel, entries=[], prune_hidden=True)
        self.assertEqual(self.report(stdout)['pruned'], ['gone-rotated'])
        self.assertEqual(sorted(relay(self.config.read_text())), ['bare-id', 'keep-visible', 'shared-id', 'zen-only'])

    def test_prune_with_variant_sync_and_missing_row_left_to_hangar(self):
        self.config.write_text('''{
  "provider": {
    "opencode-go-relay": {
      "models": {
        "old-hidden": { "name": "Old", "variants": {} },
        "muse-spark-1.2-contributor": { "name": "Spark", "variants": { "high": { "reasoningEffort": "high" } } }
      }
    }
  }
}''')
        panel = {'models': [
            {'provider': 'opencode-go', 'id': 'old-hidden', 'visible': False},
            {'provider': 'opencode-go', 'id': 'muse-spark-1.2-contributor', 'visible': True},
            {'provider': 'opencode-go', 'id': 'deepseek-v4.1-flash', 'visible': True},
        ]}
        catalog = {'opencode-go': {'models': {
            'muse-spark-1.2-contributor': {'name': 'Spark 1.2', 'reasoning_options': [
                {'type': 'effort', 'values': ['low', 'high']}]},
            'deepseek-v4.1-flash': {'name': 'DeepSeek V4.1 Flash', 'reasoning': False, 'cost': {'input': 0.15}},
        }}}
        stdout, _ = self.sync(panel=panel, catalog=catalog, entries=[], prune_hidden=True)
        text = self.config.read_text()
        self.assertNotIn('old-hidden', text)
        self.assertEqual(self.report(stdout)['pruned'], ['old-hidden'])
        # A visible row missing from the block is hangar's to add; the
        # script reports it and adds nothing.
        self.assertEqual(relay(text), {
            'muse-spark-1.2-contributor': {'name': 'Spark', 'variants': {
                'low': {'reasoningEffort': 'low'}, 'high': {'reasoningEffort': 'high'}}},
        })
        self.assertIn("hangar's relay sync adds it",
                      self.report(stdout)['models']['deepseek-v4.1-flash']['skipped'])

    def test_cli_hangar_config_qualified_and_bare_entries(self):
        hangar = self.dir/'config.yaml'
        hangar.write_text(HANGAR)
        panel = self.dir/'panel.json'
        panel.write_text(json.dumps(PANEL))
        catalog = self.dir/'catalog.json'
        catalog.write_text(json.dumps(CATALOG))

        def run(*flags):
            argv = ['ocgo-variants-sync.py', str(self.config), '--panel-json', str(panel),
                    '--catalog-json', str(catalog), '--hangar-config', str(hangar)] + list(flags)
            out, err = io.StringIO(), io.StringIO()
            with mock.patch.object(sys, 'argv', argv), contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                ocgo.main()
            return out.getvalue(), err.getvalue()

        # a panel snapshot taken before anything was hidden: models.hidden is the
        # only source. "opencode-go/zen-only" and the bare id hide relay entries;
        # "codex/shared-id" does not.
        nothing_hidden = {'models': [row for row in PANEL['models'] if row['visible']], 'unknown_hidden': []}
        panel.write_text(json.dumps(nothing_hidden))
        stdout, stderr = run('--dry-run', '--prune-hidden')
        self.assertEqual((self.config.read_text(), stderr, self.backups()), (FIXTURE, '', []))
        self.assertIn('would prune (dry-run): bare-id, zen-only\n', stdout)
        self.assertEqual(self.report(stdout)['pruned'], ['bare-id', 'zen-only'])

        panel.write_text(json.dumps(PANEL))
        stdout, stderr = run('--dry-run', '--prune-hidden')
        self.assertEqual((self.config.read_text(), self.backups()), (FIXTURE, []))
        self.assertIn('would prune (dry-run): bare-id, muse-ember-1.0, zen-only\n', stdout)
        stdout, stderr = run('--prune-hidden')
        self.assertEqual((self.config.read_text(), stderr), (PRUNED, ''))
        self.assertEqual([b.read_text() for b in self.backups()], [FIXTURE])
        stdout, stderr = run()  # nothing stale left: a plain run stays quiet
        self.assertEqual((stderr, self.report(stdout)['hidden_present']), ('', []))

    def test_cli_missing_hangar_config_is_an_error(self):
        panel = self.dir/'panel.json'
        panel.write_text(json.dumps(PANEL))
        catalog = self.dir/'catalog.json'
        catalog.write_text(json.dumps(CATALOG))
        argv = ['ocgo-variants-sync.py', str(self.config), '--panel-json', str(panel), '--catalog-json', str(catalog),
                '--hangar-config', str(self.dir/'nope.yaml')]
        with mock.patch.object(sys, 'argv', argv), contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as caught:
            ocgo.main()
        self.assertEqual(caught.exception.code, 2)
        self.assertEqual(self.config.read_text(), FIXTURE)


class RemoveMembersTests(unittest.TestCase):
    THREE = '{\n  "a": 1,\n  "b": 2,\n  "c": 3\n}'

    def test_positions(self):
        cases = [
            (self.THREE, {'b'}, '{\n  "a": 1,\n  "c": 3\n}'),
            (self.THREE, {'a'}, '{\n  "b": 2,\n  "c": 3\n}'),
            (self.THREE, {'c'}, '{\n  "a": 1,\n  "b": 2\n}'),
            (self.THREE, {'a', 'b'}, '{\n  "c": 3\n}'),
            (self.THREE, {'b', 'c'}, '{\n  "a": 1\n}'),
            (self.THREE, {'a', 'c'}, '{\n  "b": 2\n}'),
            (self.THREE, {'a', 'b', 'c'}, '{\n}'),
            ('{\n  "a": 1\n}', {'a'}, '{\n}'),
            ('{\n  "a": 1,\n}', {'a'}, '{\n}'),  # JSONC trailing comma
            ('{ "a": 1, "b": 2 }', {'b'}, '{ "a": 1 }'),
            ('{ "a": 1, "b": 2 }', {'a'}, '{ "b": 2 }'),
            ('{"a": 1, "b": 2}', {'b'}, '{"a": 1}'),
            ('{"a": 1, "b": 2}', {'a'}, '{ "b": 2}'),
            ('{"a": 1, "b": 2}', {'a', 'b'}, '{}'),
            ('{"a": 1, "b": 2,}', {'a', 'b'}, '{}'),
            # a comment above a removed first member stays: it is part of the object's text
            ('{\n  // header\n  "a": 1,\n  "b": 2,\n  "c": 3\n}', {'a'}, '{\n  // header\n  "b": 2,\n  "c": 3\n}'),
            # the kept member's own trailing comment and the comment about b both stay,
            # and no comma lands at the end of a line comment
            ('{\n  "a": 1,  // trailing on a\n  // about b\n  "b": 2,\n\n  "c": 3\n}', {'b'},
             '{\n  "a": 1,  // trailing on a\n  // about b\n\n  "c": 3\n}'),
            ('{\n  "a": 1,  // keep\n  // about c\n  "c": 3\n}', {'c'}, '{\n  "a": 1  // keep\n  // about c\n}'),
            ('{\n  "a": 1, /* after a */\n  "b": 2,\n  "c": 3\n}', {'b'}, '{\n  "a": 1, /* after a */\n  "c": 3\n}'),
            ('{\n  "a": {\n    "x": 1,\n    "y": 2\n  },\n  "b": {\n    "x": 2\n  },\n  "c": 3\n}', {'b'},
             '{\n  "a": {\n    "x": 1,\n    "y": 2\n  },\n  "c": 3\n}'),
            ('{"b": {"a": 1, "b": 2}, "a": 1}', {'b'}, '{ "a": 1}'),  # nested keys never match
            ('{\n  "a": 1,\n\n\n  "b": 2,\n  "c": 3\n}', {'b'}, '{\n  "a": 1,\n  "c": 3\n}'),
            ('{ "a": 1, "b": 2, "c": 3 }', {'b', 'c'}, '{ "a": 1 }'),
        ]
        for text, keys, want in cases:
            with self.subTest(keys=sorted(keys), text=text):
                out = cut(text, keys)
                self.assertEqual(out, want)
                self.assertEqual(ocgo.Document(out).value,
                                 {k: v for k, v in ocgo.Document(text).value.items() if k not in keys})

    def test_path_targets_the_named_object(self):
        text = '{"x": {"a": 1, "b": 2}, "y": {"a": 3, "b": 4}}'
        self.assertEqual(cut(text, {'b'}, ('x',)), '{"x": {"a": 1}, "y": {"a": 3, "b": 4}}')
        self.assertEqual(cut(text, {'a', 'b'}, ('y',)), '{"x": {"a": 1, "b": 2}, "y": {}}')

    def test_every_subset_stays_valid_in_common_layouts(self):
        layouts = [
            '{"a": 1, "b": 2, "c": 3, "d": 4, "e": 5}',
            '{\n  "a": 1,\n  "b": 2,\n  "c": 3,\n  "d": 4,\n  "e": 5\n}',
            '{\n  "a": 1, // A\n  /* b */ "b": 2,\n\n  "c": 3 ,\n  "d": 4,\n  "e": 5,\n}',
        ]
        for layout in layouts:
            full = ocgo.Document(layout).value
            for n in range(len(full)+1):
                for keys in itertools.combinations(full, n):
                    out = cut(layout, set(keys))
                    self.assertEqual(ocgo.Document(out).value, {k: v for k, v in full.items() if k not in keys},
                                     (layout, keys, out))
                    self.assertTrue(is_subsequence(out, layout), 'removal must only delete bytes')


class HiddenSourceTests(unittest.TestCase):
    def test_hangar_config_block_list(self):
        self.assertEqual(ocgo.hidden_entries(HANGAR), ENTRIES)

    def test_hangar_config_variants(self):
        indentless = 'models:\n  hidden:\n  - a\n  - opencode-go/b\nproviders: {}\n'
        self.assertEqual(ocgo.hidden_entries(indentless), ['a', 'opencode-go/b'])
        quoted = ('models:\n  hidden:\n    - "bare id"  # quoted\n    - \'opencode-go/x\'\n'
                  '    # comment line\n    - \n    - y#not-a-comment\n')
        self.assertEqual(ocgo.hidden_entries(quoted), ['bare id', 'opencode-go/x', 'y#not-a-comment'])
        self.assertEqual(ocgo.hidden_entries('models:\n  hidden: [a, \'opencode-go/b\', "c"]  # flow\n'),
                         ['a', 'opencode-go/b', 'c'])
        self.assertEqual(ocgo.hidden_entries('models: {hidden: [a, b]}'), ['a', 'b'])
        self.assertEqual(ocgo.hidden_entries('models:\n  hidden: []\n'), [])
        self.assertEqual(ocgo.hidden_entries('models: {}'), [])
        self.assertEqual(ocgo.hidden_entries('models:\n  other: 1\n'), [])

    def test_no_models_block(self):
        self.assertEqual(ocgo.hidden_entries('server:\n  bind: 127.0.0.1:8080\n'), [])
        self.assertEqual(ocgo.hidden_entries(''), [])

    def test_unsupported_layout_raises_instead_of_reading_as_nothing_hidden(self):
        for text in ['models:\n  hidden: {}\n', 'models: {hidden: x}\n', 'models: null\n',
                     'models:\n  hidden: [a,\n', 'models:\n  hidden: !!seq [a]\n']:
            with self.subTest(text=text), self.assertRaises(ValueError):
                ocgo.hidden_entries(text)

    def test_hidden_ids_mirror_hangar_visibility(self):
        self.assertEqual(ocgo.hidden_ids(PANEL, ENTRIES), {'bare-id', 'muse-ember-1.0', 'zen-only'})
        self.assertEqual(ocgo.hidden_ids({'models': []}, ['opencode-go/zen-only', 'bare-id', 'codex/x', 'zai/y']),
                         {'zen-only', 'bare-id'})
        self.assertEqual(ocgo.hidden_ids({'models': [], 'unknown_hidden': ['opencode-go/rotated', 'bare']}, []),
                         {'rotated', 'bare'})
        # entries hangar could not verify (stale or failed catalog) are hidden all the same
        self.assertEqual(ocgo.hidden_ids({'models': [], 'unknown_hidden': [], 'unverified_hidden': ['opencode-go/rotated', 'bare']}, []),
                         {'rotated', 'bare'})
        self.assertEqual(ocgo.hidden_ids({'models': [], 'unverified_hidden': ['opencode-go/x']}, []), {'x'})
        # hangar marshals an empty unknown_hidden as null; that must read as "nothing", not crash
        live_shape = {'models': [{'provider': 'opencode-go', 'id': 'x', 'visible': False}], 'unknown_hidden': None}
        self.assertEqual(ocgo.hidden_ids(live_shape, []), {'x'})
        self.assertEqual(ocgo.hidden_ids(live_shape, ['opencode-go/y']), {'x', 'y'})
        # a hidden row of another provider never hides the relay entry with the same id
        rows = {'models': [{'provider': 'codex', 'id': 'same', 'visible': False},
                           {'provider': 'opencode-go', 'id': 'same', 'visible': True}]}
        self.assertEqual(ocgo.hidden_ids(rows, []), set())


class FetchTests(unittest.TestCase):
    def test_every_fetch_sends_a_client_user_agent(self):
        # models.dev answers urllib's default "Python-urllib" agent with 403; the
        # opener only adds that default when the request carries no User-agent.
        seen = []

        def urlopen(request, timeout):
            seen.append(request)
            return io.StringIO(json.dumps({'url': request.full_url}))

        with mock.patch.object(ocgo.urllib.request, 'urlopen', urlopen):
            self.assertEqual(ocgo.fetch('https://models.dev/api.json'), {'url': 'https://models.dev/api.json'})
            self.assertEqual(ocgo.fetch('http://127.0.0.1:8080/api/admin/models', {'X-Hangar-Trust': 'secret'}),
                             {'url': 'http://127.0.0.1:8080/api/admin/models'})
        self.assertEqual(len(seen), 2)
        for request in seen:
            self.assertTrue(request.has_header('User-agent'))
            self.assertEqual(request.get_header('User-agent'), ocgo.USER_AGENT)
        self.assertEqual(seen[1].get_header('X-hangar-trust'), 'secret')  # per-call headers still merge in
        self.assertIsNone(seen[0].get_header('X-hangar-trust'))


if __name__ == '__main__':
    unittest.main()
