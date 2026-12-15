#!/usr/bin/env python3
import importlib.util
import io
import json
import os
import pathlib
import re
import tempfile
import unittest
import urllib.error
from unittest import mock

SCRIPT_PATH = pathlib.Path(__file__).resolve().parent / "generate-release-notes.py"
SPEC = importlib.util.spec_from_file_location("generate_release_notes", SCRIPT_PATH)
assert SPEC and SPEC.loader
MOD = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(MOD)


class GenerateReleaseNotesTests(unittest.TestCase):
    def test_manual_pr_notes_override_and_heading_sanitization(self):
        pr_body = (
            "## Summary\nSome details.\n\n"
            "<!-- release-notes -->\n"
            "## v0.7.14 (2026-12-15)\n"
            "## 中文\n"
            "- **双规划卡片**：支持审批执行。\n\n"
            "### English\n"
            "- **Plan cards**: Support approve and implement.\n"
            "<!-- /release-notes -->\n"
        )
        notes = MOD.generate_release_notes(
            tag="v0.7.14",
            prev_tag="v0.7.13",
            pr_number="6",
            pr_title="feat(ai): plan cards",
            pr_author="banmashushu",
            pr_body=pr_body,
            commits=[],
            disable_llm=True,
        )
        self.assertIn("### 中文", notes)
        self.assertIn("### English", notes)
        self.assertNotIn("## v0.7.14", notes)
        self.assertNotIn("\n## ", "\n" + notes)

    def test_template_commented_placeholder_is_ignored(self):
        pr_body = (
            "## 更新日志 / Release Notes\n"
            "<!-- release-notes -->\n"
            "<!--\n### 中文\n- **功能亮点**：说明\n\n### English\n- **Highlight**: Summary\n-->\n"
            "<!-- /release-notes -->\n"
        )
        self.assertEqual(MOD.extract_manual_pr_notes(pr_body), "")

    def test_fallback_filters_test_and_chore_noise(self):
        commits = [
            {"sha": "1", "short": "111", "subject": "test(ai,ui): wait for cancelled turn persistence"},
            {"sha": "2", "short": "222", "subject": "chore(release): v0.7.13"},
            {"sha": "3", "short": "333", "subject": "feat(engine,ui): persist AI edited reviews and turn checkpoints"},
            {"sha": "4", "short": "444", "subject": "fix(ui): keep AI chat scrolled to bottom during streaming"},
        ]
        notes = MOD.generate_release_notes(
            tag="v0.7.14",
            prev_tag="v0.7.13",
            pr_number="8",
            pr_title="feat(ai): interactive plan cards",
            pr_author="banmashushu",
            pr_body="",
            commits=commits,
            disable_llm=True,
        )
        self.assertTrue(MOD.is_valid_bilingual_notes(notes), notes)
        self.assertIn("interactive plan cards (#8 by @banmashushu)", notes)
        self.assertIn("persist AI edited reviews", notes)
        self.assertIn("keep AI chat scrolled to bottom", notes)
        self.assertNotIn("wait for cancelled turn persistence", notes)
        self.assertNotIn("chore(release)", notes)

    def test_llm_bilingual_generation_and_model_fallback(self):
        seen_requests = []

        class FakeResp:
            def __init__(self, payload: bytes):
                self._payload = payload

            def read(self) -> bytes:
                return self._payload

            def __enter__(self):
                return self

            def __exit__(self, *args):
                return False

        def fake_urlopen(req, timeout=35.0):
            body = json.loads(req.data.decode("utf-8"))
            seen_requests.append((req.full_url, req.get_header("Authorization"), body))
            # First model returns HTTP 429; second model succeeds.
            if body.get("model") == "openai/gpt-4.1-mini":
                raise urllib.error.HTTPError(
                    req.full_url, 429, "Too Many Requests", {}, io.BytesIO(b"rate limited")
                )
            resp = {
                "choices": [
                    {
                        "message": {
                            "content": (
                                "```markdown\n"
                                "### 中文\n\n"
                                "- **AI 改动与检查点持久化**：重启或升级 Gode 后自动恢复待审阅文件与「回到此处」按钮。\n\n"
                                "### English\n\n"
                                "- **Persisted AI reviews & checkpoints**: Pending AI edits and Restore Checkpoint buttons now survive restarts and updates.\n"
                                "```"
                            )
                        }
                    }
                ]
            }
            return FakeResp(json.dumps(resp).encode("utf-8"))

        with mock.patch.dict(
            os.environ,
            {
                "GH_TOKEN": "ghs_test_token",
                "RELEASE_NOTES_BASE_URL": "https://models.github.ai/inference",
            },
            clear=False,
        ), mock.patch.object(MOD.urllib.request, "urlopen", side_effect=fake_urlopen):
            os.environ.pop("RELEASE_NOTES_API_KEY", None)
            os.environ.pop("RELEASE_NOTES_MODEL", None)
            notes = MOD.generate_release_notes(
                tag="v0.7.14",
                prev_tag="v0.7.13",
                pr_number="9",
                pr_title="feat(ai): plan cards and persistence",
                pr_author="banmashushu",
                pr_body="Adds plan cards",
                commits=[{"sha": "a", "short": "aaa", "subject": "feat(engine): persist checkpoints"}],
            )

        self.assertEqual(len(seen_requests), 2)
        self.assertEqual(seen_requests[0][0], "https://models.github.ai/inference/chat/completions")
        self.assertEqual(seen_requests[0][1], "Bearer ghs_test_token")
        self.assertEqual(seen_requests[1][2]["model"], "openai/gpt-4o-mini")
        self.assertTrue(MOD.is_valid_bilingual_notes(notes), notes)
        self.assertNotIn("```", notes)
        self.assertIn("AI 改动与检查点持久化", notes)

    def test_prepend_changelog_compatible_with_release_yml_extractor(self):
        with tempfile.TemporaryDirectory() as tmp:
            cl = pathlib.Path(tmp) / "CHANGELOG.md"
            cl.write_text("# Changelog\n\n## v0.7.13 (2026-12-15)\n\n- old item\n", encoding="utf-8")
            notes = "### 中文\n\n- **新功能**：测试\n\n### English\n\n- **Feature**: Test"
            MOD.prepend_changelog(cl, "v0.7.14", "2026-12-15", notes)
            txt = cl.read_text(encoding="utf-8")
            # Exact regex used in .github/workflows/release.yml
            m = re.search(r"^##\s+" + re.escape("v0.7.14") + r"\b.*?\n(.*?)(?=^##\s+v|\Z)", txt, re.M | re.S)
            self.assertIsNotNone(m)
            self.assertEqual(m.group(1).strip(), notes)
            self.assertIn("## v0.7.13 (2026-12-15)", txt)


if __name__ == "__main__":
    unittest.main()
