"""Tests for hangar-t3-sync.py using only temporary configs and a mocked API."""
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location("hangar_t3_sync", Path(__file__).with_name("hangar-t3-sync.py"))
sync = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sync)

CONFIG = """{
  // file comment
  "provider": {
    "opencode-go-relay": {
      "options": {"baseURL": "https://example.test/a//b", "apiKey": "fixture-key"},
      "models": {
        "deepseek": {"variants": {"high": {"chat_template_kwargs": {"thinking":true}}}}, // keep custom
        "hide": {"name": "Hide"},
        "stale": {"name": "Stale"}, // absent from catalog
        "deprecated": {"status": "deprecated"},
        "disabled": {"disabled": true},
        "false-marker": {"disabled": false},
        "null-marker": {"status": null},
      },
      "npm": "custom"
    },
    "unrelated": {"models": {"hide": {}}},
    "broken-upstream": {"models": {"hide": {}}},
    "older-api": {"models": {"hide": {}}},
    "without-models": {"name": "Works"},
  },
}
"""

WANT = {
    "blocks": [
        {
            "prefix": "opencode-go-relay/",
            "hidden": ["hide", "deprecated", "disabled", "false-marker", "null-marker"],
            "models": [
                {"id": "bare", "name": "Bare", "variants": {}},
                {"id": "deepseek", "name": "Overwrite?"},
                {"id": "hide", "name": "Hidden despite a conflicting row"},
            ],
        },
        {"prefix": "tinygrad/", "hidden": [], "models": [{"id": "bare", "name": "Bare"}]},
        {"prefix": "without-models/", "hidden": [], "models": [{"id": "bare", "name": "Bare", "variants": {}}]},
        {"prefix": "broken-upstream/", "hidden": ["hide"], "models": [], "catalog_unavailable": True},
        {"prefix": "older-api/", "hidden": ["hide"]},
    ],
}


class OpencodeConfigTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.directory = Path(temp.name)
        self.config = self.directory / "opencode.jsonc"
        self.original = b"\xef\xbb\xbf" + CONFIG.replace("\n", "\r\n").encode()
        self.config.write_bytes(self.original)
        self.config.chmod(0o640)

    def test_exact_bytes_mode_logs_and_no_backup(self):
        expected = CONFIG.replace('        "hide": {"name": "Hide"},\n', "", 1)
        expected = expected.replace('      },\n      "npm"', '''        "bare": {
          "name": "Bare",
          "variants": {}
        },
      },
      "npm"''', 1)
        expected = expected.replace('"without-models": {"name": "Works"}',
                                    '"without-models": {"name": "Works","models":{"bare":{"name":"Bare","variants":{}}}}')
        log = io.StringIO()
        with contextlib.redirect_stdout(log):
            sync.sync_opencode(self.config, WANT)
        self.assertEqual(self.config.read_bytes(), b"\xef\xbb\xbf" + expected.replace("\n", "\r\n").encode())
        self.assertEqual(self.config.stat().st_mode & 0o777, 0o640)
        self.assertEqual(list(self.directory.iterdir()), [self.config])
        self.assertIn("provider block missing reason=api block=tinygrad", log.getvalue())
        self.assertEqual(log.getvalue().count("opencode models synced"), 2)
        self.assertIn("block=opencode-go-relay added=['bare'] removed=['hide']", log.getvalue())
        with mock.patch.object(sync.os, "replace") as replace, contextlib.redirect_stdout(io.StringIO()):
            sync.sync_opencode(self.config, WANT)
        replace.assert_not_called()

    def test_insert_after_inline_comment_and_remove_final_run(self):
        original = '''{"provider":{"relay":{"models":{
  "keep": {"name":"Keep"}, // explanatory text
  "x": {},
  "y": {} // last entry note
}}}}'''
        want = {"blocks": [{"prefix": "relay/", "hidden": ["x", "y"], "models": [
            {"id": "new", "name": "New", "limit": {"context": 1000, "output": 500},
             "cost": {"input": 0, "output": 0.6, "cache_read": 0.003},
             "temperature": False, "tool_call": True, "reasoning": True,
             "variants": {"high": {"reasoningEffort": "high"}}},
        ]}]}
        updated, _, _ = sync.edit_opencode_models(original, want)
        self.assertIn('"keep": {"name":"Keep"}, // explanatory text', updated)
        self.assertIn("// last entry note\n", updated)
        models = sync.Document(updated).value["provider"]["relay"]["models"]
        self.assertEqual(set(models), {"keep", "new"})
        self.assertEqual(models["new"], {k: v for k, v in want["blocks"][0]["models"][0].items() if k != "id"})

    def test_unmapped_native_block_is_untouched(self):
        # CP-06: the sync edits only the blocks the API maps. A native block
        # hangar does not own stays byte-for-byte, and the mapped block carries
        # the context limit the payload supplies.
        native = self.directory / "native.jsonc"
        native.write_text('{"provider":{"unmapped":{"models":{"keep":{"name":"Keep"}}},'
                          '"mapped":{"models":{}}}}')
        want = {"blocks": [{"prefix": "mapped/", "hidden": [], "models": [
            {"id": "m", "name": "M", "limit": {"context": 1024}}]}]}
        updated, changes, missing = sync.edit_opencode_models(native.read_text(), want)
        self.assertEqual(missing, [])
        self.assertEqual(changes, [("mapped", ["m"], [])])
        self.assertIn('"unmapped":{"models":{"keep":{"name":"Keep"}}}', updated)
        models = sync.Document(updated).value["provider"]["mapped"]["models"]
        self.assertEqual(models["m"], {"name": "M", "limit": {"context": 1024}})

    def test_missing_and_malformed_configs_are_never_written(self):
        malformed = self.directory / "malformed.jsonc"
        malformed.write_text('{"provider": @}')
        with mock.patch.object(sync.os, "replace") as replace:
            with self.assertRaises(ValueError):
                sync.sync_opencode(malformed, WANT)
            with self.assertRaises(FileNotFoundError):
                sync.sync_opencode(self.directory / "missing.jsonc", WANT)
        replace.assert_not_called()
        self.assertEqual(malformed.read_text(), '{"provider": @}')

    def test_flag_overrides_env_and_keeps_settings_behavior(self):
        settings = self.directory / "settings.json"
        settings.write_text(json.dumps({
            "providerInstances": {"work": {"driver": "codex"}},
            "providerModelPreferences": {"work": {"hiddenModels": ["old"], "modelOrder": ["new"]}},
        }))
        payload = {"instances": {
            "opencode": WANT,
            "codex": {"blocks": [{"prefix": "", "hidden": ["disabled"], "models": []}]},
        }}
        with mock.patch.dict(os.environ, {"HANGAR_URL": "https://hangar.test/v1", "HANGAR_KEY": "fixture",
                                          "OPENCODE_CONFIG": str(self.directory / "wrong.json")}, clear=True), \
             mock.patch.object(sync, "SETTINGS", str(settings)), \
             mock.patch.object(sync, "CACHE_DIR", str(self.directory)), \
             mock.patch.object(sync.urllib.request, "urlopen", return_value=io.StringIO(json.dumps(payload))) as fetch, \
             contextlib.redirect_stdout(io.StringIO()):
            sync.main(["--opencode-config", str(self.config)])
        self.assertEqual(fetch.call_args.args[0].full_url, "https://hangar.test/v1/t3-model-preferences")
        self.assertIn(b'"bare"', self.config.read_bytes())
        self.assertEqual(json.loads(settings.read_text())["providerModelPreferences"]["work"],
                         {"hiddenModels": ["disabled"], "modelOrder": ["new"]})

    def test_env_syncs_without_a_t3_settings_file(self):
        with mock.patch.dict(os.environ, {"OPENCODE_CONFIG": str(self.config)}, clear=True), \
             mock.patch.object(sync, "SETTINGS", str(self.directory / "missing-settings.json")), \
             mock.patch.object(sync.urllib.request, "urlopen", return_value=io.StringIO(
                 json.dumps({"instances": {"opencode": WANT}}))) as fetch, \
             contextlib.redirect_stdout(io.StringIO()):
            sync.main([])
        self.assertEqual(fetch.call_args.args[0].full_url, "https://example.test/a//b/v1/t3-model-preferences")
        self.assertEqual(fetch.call_args.args[0].get_header("Authorization"), "Bearer fixture-key")
        self.assertIn(b'"bare"', self.config.read_bytes())


if __name__ == "__main__":
    unittest.main()
