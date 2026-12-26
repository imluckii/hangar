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
        "stale": {"name": "Stale"}, // absent from catalog: a stray
        "deprecated": {"status": "deprecated"},
        "disabled": {"disabled": true},
        "false-marker": {"disabled": false},
        "null-marker": {"status": null},
        "unsized": {"name": "Unsized"},
      },
      "npm": "custom"
    },
    "zai-coding-plan": {
      "models": {
        "kept": {"name": "Kept"},
        "junk": {"name": "Junk"}
      }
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
            "catalog": ["bare", "deepseek", "hide", "unsized"],
            "models": [
                {"id": "bare", "name": "Bare", "variants": {}},
                {"id": "deepseek", "name": "Overwrite?"},
                {"id": "hide", "name": "Hidden despite a conflicting row"},
                {"id": "unsized", "name": "Unsized", "limit": {"context": 262144, "output": 8192}},
            ],
        },
        {
            "prefix": "zai-coding-plan/", "hidden": [], "catalog": ["kept"],
            "models": [{"id": "kept", "name": "Kept"}], "models_dev_backed": True,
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
        # The two members go with their commas; the comment after the stray
        # stays, like every other byte outside the removed members.
        expected = CONFIG.replace(' // keep custom\n        "hide": {"name": "Hide"},\n'
                                  '        "stale": {"name": "Stale"}, // absent from catalog: a stray\n',
                                  ' // keep custom // absent from catalog: a stray\n', 1)
        expected = expected.replace('"unsized": {"name": "Unsized"}',
                                    '"unsized": {"name": "Unsized","limit":{"context":262144,"output":8192}}')
        expected = expected.replace('      },\n      "npm"', '''        "bare": {
          "name": "Bare",
          "variants": {}
        },
      },
      "npm"''', 1)
        expected = expected.replace('"junk": {"name": "Junk"}', '"junk": {"name": "Junk","status":"deprecated"}')
        expected = expected.replace('"without-models": {"name": "Works"}',
                                    '"without-models": {"name": "Works","models":{"bare":{"name":"Bare","variants":{}}}}')
        log = io.StringIO()
        with contextlib.redirect_stdout(log):
            sync.sync_opencode(self.config, WANT)
        self.assertEqual(self.config.read_bytes(), b"\xef\xbb\xbf" + expected.replace("\n", "\r\n").encode())
        self.assertEqual(self.config.stat().st_mode & 0o777, 0o640)
        self.assertEqual(list(self.directory.iterdir()), [self.config])
        self.assertIn("provider block missing reason=api block=tinygrad", log.getvalue())
        # The hidden row and the stray go from the relay block (the stray
        # named as such); the models.dev-backed block keeps its stray, marked;
        # the unsized entry gains its limit.
        self.assertIn("block=opencode-go-relay added=['bare'] removed=['hide', 'stale'] "
                      "removed_not_in_catalog=['stale'] sized=['unsized']", log.getvalue())
        self.assertIn("block=zai-coding-plan added=[] removed=[] deprecated=['junk']", log.getvalue())
        self.assertEqual(log.getvalue().count("opencode models synced"), 3)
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
        self.assertEqual([(c["block"], c["added"], c["removed"]) for c in changes], [("mapped", ["m"], [])])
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


class StrayTests(unittest.TestCase):
    """C4 in the remote sync: a stray goes under a plain block on a fresh
    catalog, is kept on last-good, and is deprecated under a models.dev-backed
    block; marked entries are never touched; a payload without a catalog (an
    older hangar) judges nothing."""

    CONFIG = '''{"provider":{
      "relay":{"models":{"live":{"name":"Live"},"hand-placed":{"name":"Hand"},"marked":{"status":"deprecated"}}},
      "zai-coding-plan":{"models":{"kept":{"name":"Kept"},"junk":{"name":"Junk"}}},
      "other":{"models":{"hand-placed":{}}}
    }}'''

    def block(self, **fields):
        return {"prefix": "relay/", "hidden": [], "models": [{"id": "live", "name": "Live"}], **fields}

    def test_fresh_catalog_removes_the_stray_and_reports_it(self):
        want = {"blocks": [self.block(catalog=["live"])]}
        updated, changes, _ = sync.edit_opencode_models(self.CONFIG, want)
        models = sync.Document(updated).value["provider"]["relay"]["models"]
        self.assertEqual(sorted(models), ["live", "marked"])
        self.assertEqual(changes, [{"block": "relay", "added": [], "removed": ["hand-placed"],
                                    "removed_not_in_catalog": ["hand-placed"], "deprecated": [],
                                    "sized": [], "strays": ["hand-placed"]}])
        # other blocks stay byte for byte
        self.assertIn('"other":{"models":{"hand-placed":{}}}', updated)
        # second run: nothing left to do
        again, changes, _ = sync.edit_opencode_models(updated, want)
        self.assertEqual((again, changes), (updated, []))

    def test_last_good_listing_keeps_the_stray(self):
        for fields in ({"catalog_unavailable": True}, {"catalog": ["live"], "catalog_unavailable": True}):
            with self.subTest(fields):
                updated, changes, _ = sync.edit_opencode_models(self.CONFIG, {"blocks": [self.block(**fields)]})
                self.assertEqual((updated, changes), (self.CONFIG, []))

    def test_models_dev_backed_block_deprecates_in_place(self):
        want = {"blocks": [{"prefix": "zai-coding-plan/", "hidden": [], "catalog": ["kept"],
                            "models": [{"id": "kept", "name": "Kept"}], "models_dev_backed": True}]}
        updated, changes, _ = sync.edit_opencode_models(self.CONFIG, want)
        self.assertEqual(sync.Document(updated).value["provider"]["zai-coding-plan"]["models"]["junk"],
                         {"name": "Junk", "status": "deprecated"})
        self.assertEqual(changes[0]["deprecated"], ["junk"])
        self.assertEqual(changes[0]["removed"], [])

    def test_older_payload_without_a_catalog_judges_nothing(self):
        want = {"blocks": [{"prefix": "relay/", "hidden": [], "models": [{"id": "live", "name": "Live"}]}]}
        updated, changes, _ = sync.edit_opencode_models(self.CONFIG, want)
        self.assertIn('"hand-placed":{"name":"Hand"}', updated)
        self.assertEqual(changes, [])
        # an empty catalog, or one account's view among several, is no evidence either
        for fields in ({"catalog": []}, {"catalog": ["live"], "catalog_partial": True}):
            updated, changes, _ = sync.edit_opencode_models(self.CONFIG, {"blocks": [self.block(**fields)]})
            self.assertIn('"hand-placed":{"name":"Hand"}', updated)
            self.assertEqual(changes, [])


class LimitTests(unittest.TestCase):
    """F7 in the remote sync: an entry's limit follows the window the payload
    resolved for its row, and a row with no window leaves its entry alone."""

    CONFIG = '''{"provider":{"relay":{"models":{
      "gained": {"name": "Gained"},
      "drifted": {"name": "Drifted", "limit": {"context": 131072, "output": 32000}},
      "untouched": {"name": "Untouched", "limit": {"context": 1000}}
    }}}}'''

    def test_limits_follow_the_payload(self):
        want = {"blocks": [{"prefix": "relay/", "hidden": [], "catalog": ["gained", "drifted", "untouched"], "models": [
            {"id": "gained", "name": "Gained", "limit": {"context": 524288, "output": 8192}},
            {"id": "drifted", "name": "Drifted", "limit": {"context": 1000000, "output": 384000}},
            {"id": "untouched", "name": "Untouched"},
        ]}]}
        updated, changes, _ = sync.edit_opencode_models(self.CONFIG, want)
        models = sync.Document(updated).value["provider"]["relay"]["models"]
        self.assertEqual(models["gained"]["limit"], {"context": 524288, "output": 8192})
        self.assertEqual(models["drifted"]["limit"], {"context": 1000000, "output": 384000})
        self.assertEqual(models["untouched"]["limit"], {"context": 1000})
        self.assertEqual(sorted(changes[0]["sized"]), ["drifted", "gained"])
        # the rest of the entry is byte for byte
        self.assertIn('"drifted": {"name": "Drifted", "limit": {"context": 1000000, "output": 384000}}', updated)
        # second run: nothing left to do
        again, changes, _ = sync.edit_opencode_models(updated, want)
        self.assertEqual((again, changes), (updated, []))


class PassthroughTests(unittest.TestCase):
    """F1 in the remote sync: a block the operator wired is passed through, a
    keyless provider is still hidden and the hide is logged per block."""

    OPENCODE = '''{
      // the operator's own providers
      "provider": {
        "openhands": {"npm": "@ai-sdk/openai", "options": {"baseURL": "https://proxy.test", "apiKey": "fixture"}, "models": {}},
        "zai-coding-plan": {"npm": "@ai-sdk/openai-compatible", "options": {"baseURL": "http://127.0.0.1:8080/v1"}, "models": {}},
        "opencode": {"models": {"zen-free": {"status": "deprecated"}}},
        "sdk-only": {"npm": "@ai-sdk/openai-compatible"},
        "empty-npm": {"npm": "", "options": {"baseURL": " "}},
        "xai": {"npm": "@ai-sdk/xai", "options": {"baseURL": "https://x.test"}}
      },
      "disabled_providers": ["xai"]
    }
    '''
    WANT = {"blocks": [{"prefix": "zai-coding-plan/", "hidden": ["glm-5.3"], "models": []}], "passthrough": []}
    CACHE = {"status": "ready", "models": [{"slug": "openhands/coder"}, {"slug": "opencode/zen-free"},
                                           {"slug": "zai-coding-plan/glm-5.4"}, {"slug": "zai-coding-plan/glm-5.3"},
                                           {"slug": "xai/grok"}]}

    def test_wired_blocks_read_from_the_opencode_config(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        cfg = Path(tmp.name) / "opencode.jsonc"
        cfg.write_text(self.OPENCODE)
        # Only the fixture is consulted: never this box's real config.
        patch = mock.patch.object(sync, "config_candidates", lambda arg=None: [arg])
        patch.start()
        self.addCleanup(patch.stop)
        self.assertEqual(sync.wired_blocks(str(cfg)), {"openhands", "sdk-only", "zai-coding-plan"})
        self.assertEqual(sync.wired_blocks(str(Path(tmp.name) / "missing.jsonc")), set())
        cfg.write_text('{"provider":{"a":{"npm":"x"}},"disabled_providers":"a"}')
        self.assertEqual(sync.wired_blocks(str(cfg)), set(), "an unreadable disabled list trusts nothing")
        cfg.write_text('{"provider": @}')
        self.assertEqual(sync.wired_blocks(str(cfg)), set())

    def test_hidden_for_passes_wired_blocks_through_and_hides_keyless_ones(self):
        want = self.WANT
        passthrough = {"openhands/"}
        got = sync.hidden_for(want, [m["slug"] for m in self.CACHE["models"]], [], passthrough)
        self.assertEqual(got, ["opencode/zen-free", "xai/grok", "zai-coding-plan/glm-5.3"])
        # without the wiring the operator's block is unmanaged and hidden
        got = sync.hidden_for(want, [m["slug"] for m in self.CACHE["models"]], [], set())
        self.assertIn("openhands/coder", got)

    def test_sync_settings_logs_unmanaged_hides_and_unhides_a_wired_block(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        directory = Path(tmp.name)
        settings = directory / "settings.json"
        settings.write_text(json.dumps({
            "providerInstances": {"opencode": {"driver": "opencode"}},
            "providerModelPreferences": {"opencode": {"hiddenModels": ["openhands/coder"], "modelOrder": []}},
        }))
        (directory / "opencode.json").write_text(json.dumps(self.CACHE))
        cfg = directory / "opencode.jsonc"
        cfg.write_text(self.OPENCODE)
        payload = {"instances": {"opencode": self.WANT}}

        def run():
            log = io.StringIO()
            with mock.patch.object(sync, "SETTINGS", str(settings)), \
                 mock.patch.object(sync, "CACHE_DIR", str(directory)), \
                 mock.patch.object(sync, "config_candidates", lambda arg=None: [arg, str(cfg)]), \
                 mock.patch.object(sync.urllib.request, "urlopen", return_value=io.StringIO(json.dumps(payload))), \
                 contextlib.redirect_stdout(log):
                sync.main(["--opencode-config", str(cfg)])
            return log.getvalue()

        log = run()
        prefs = json.loads(settings.read_text())["providerModelPreferences"]["opencode"]
        # openhands is wired: un-hidden. opencode and xai (disabled in the opencode
        # config, so not passed through) are keyless leaks: hidden and logged.
        self.assertEqual(prefs["hiddenModels"],
                         ["opencode/zen-free", "xai/grok", "zai-coding-plan/glm-5.3"])
        self.assertIn("t3 picker: hid 1 slugs under unmanaged block opencode\n", log)
        self.assertIn("t3 picker: hid 1 slugs under unmanaged block xai\n", log)
        self.assertNotIn("unmanaged block openhands", log)
        self.assertNotIn("unmanaged block zai-coding-plan", log)
        # an unchanged run says nothing more
        before = settings.stat().st_mtime_ns
        log = run()
        self.assertEqual(settings.stat().st_mtime_ns, before)
        self.assertNotIn("t3 picker:", log)

    def test_fallback_honors_a_passthrough(self):
        want = {"blocks": [{"prefix": "zai-coding-plan/", "hidden": ["glm-5.3"]}], "passthrough": ["ollama/"]}
        current = ["ollama/llama3", "opencode-go/leak", "zai-coding-plan/glm-5.3", "zai-coding-plan/glm-5.4"]
        self.assertEqual(sync.hidden_for(want, None, current), ["opencode-go/leak", "zai-coding-plan/glm-5.3"])
        # a bare-id driver is hangar's wholesale
        codex = {"blocks": [{"prefix": "", "hidden": ["gpt-6.1-sol"]}], "passthrough": ["ollama/"]}
        self.assertEqual(sync.hidden_for(codex, None, ["gpt-user-hid", "ollama/x"]), ["gpt-6.1-sol"])


if __name__ == "__main__":
    unittest.main()
