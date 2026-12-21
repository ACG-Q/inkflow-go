import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import release


class NormalizeVersionTests(unittest.TestCase):
    def test_accepts_semver_with_or_without_v_prefix(self):
        self.assertEqual(release.normalize_version("0.1.0"), "0.1.0")
        self.assertEqual(release.normalize_version("v0.1.0"), "0.1.0")
        self.assertEqual(release.normalize_version("V0.2.0-beta.1"), "0.2.0-beta.1")
        self.assertEqual(release.normalize_version("1.2.3-rc.1+build.5"), "1.2.3-rc.1+build.5")

    def test_rejects_invalid_versions(self):
        for raw in ("", "v1", "1.2", "01.2.3", "1.2.3-", "1.2.3-beta..1", "1.2.3-01"):
            with self.subTest(raw=raw):
                with self.assertRaises(release.ReleaseError):
                    release.normalize_version(raw)

    def test_detects_prerelease_but_not_build_metadata_dash(self):
        self.assertTrue(release.is_prerelease("0.2.0-beta.1"))
        self.assertTrue(release.is_prerelease("0.2.0-rc.2"))
        self.assertFalse(release.is_prerelease("0.1.0"))
        self.assertFalse(release.is_prerelease("1.0.0+build-1"))

    def test_builds_release_tag(self):
        self.assertEqual(release.release_tag("0.1.0"), "v0.1.0")
        self.assertEqual(release.release_tag("0.2.0-beta.1"), "v0.2.0-beta.1")


class UpdateMainVersionTests(unittest.TestCase):
    def test_replaces_single_version_declaration(self):
        source = 'package main\n\nvar version = "dev"\n\nfunc main() {}\n'
        updated = release.update_main_version(source, "0.1.0")
        self.assertIn('var version = "0.1.0"', updated)
        self.assertNotIn('var version = "dev"', updated)
        self.assertTrue(updated.startswith("package main"))

    def test_preserves_crlf_line_endings(self):
        source = 'package main\r\n\r\nvar version = "dev"\r\n'
        updated = release.update_main_version(source, "0.2.0-beta.1")
        self.assertEqual(updated, 'package main\r\n\r\nvar version = "0.2.0-beta.1"\r\n')

    def test_rejects_missing_or_multiple_declarations(self):
        with self.assertRaises(release.ReleaseError):
            release.update_main_version('package main\nvar other = "x"\n', "0.1.0")
        with self.assertRaises(release.ReleaseError):
            release.update_main_version(
                'package main\nvar version = "dev"\nvar version = "dev"\n',
                "0.1.0",
            )


class ReleaseNotesTests(unittest.TestCase):
    def test_classifies_conventional_commits_and_skips_release_commits(self):
        self.assertEqual(release.classify_commit("feat(ui): 新增页面"), ("新增", "- **ui**：新增页面"))
        self.assertEqual(release.classify_commit("fix: 修复问题"), ("修复", "- 修复问题"))
        self.assertEqual(release.classify_commit("perf: 优化加载"), ("优化", "- 优化加载"))
        self.assertEqual(release.classify_commit("docs: 更新文档"), ("文档", "- 更新文档"))
        self.assertEqual(release.classify_commit("test: 补充测试"), ("测试", "- 补充测试"))
        self.assertEqual(release.classify_commit("build: 调整构建"), ("构建与维护", "- 调整构建"))
        self.assertEqual(release.classify_commit("update things"), ("其他", "- update things"))
        self.assertIsNone(release.classify_commit("chore(release): v0.1.0"))
        self.assertIsNone(release.classify_commit("Merge branch 'master'"))

    def test_formats_commits_in_stable_group_order(self):
        notes = release.format_commits(
            [
                "fix: 修复问题",
                "feat: 新增功能",
                "chore(release): v0.1.0",
                "perf: 优化性能",
            ]
        )
        self.assertIn("#### 新增\n\n- 新增功能", notes)
        self.assertIn("#### 修复\n\n- 修复问题", notes)
        self.assertIn("#### 优化\n\n- 优化性能", notes)
        self.assertNotIn("chore(release)", notes)
        self.assertLess(notes.index("#### 新增"), notes.index("#### 修复"))
        self.assertLess(notes.index("#### 修复"), notes.index("#### 优化"))

    def test_empty_history_uses_initial_release_note(self):
        self.assertEqual(release.format_commits([]), "- 初始版本发布")


class ReleaseBodyTests(unittest.TestCase):
    def test_builds_stable_release_body(self):
        body = release.build_release_body(
            "0.1.0",
            False,
            "2026-12-21",
            "#### 新增\n\n- 支持分页",
        )
        self.assertIn("## Inkflow v0.1.0", body)
        self.assertIn("- 发布日期：2026-12-21", body)
        self.assertIn("- 发布类型：正式版本", body)
        self.assertIn("#### 新增\n\n- 支持分页", body)
        self.assertIn("| 平台 | 架构 | 文件 |", body)
        for artifact in (
            "inkflow-windows-amd64.exe",
            "inkflow-linux-amd64",
            "inkflow-linux-arm64",
            "inkflow-linux-armv7",
            "inkflow-linux-armv6",
            "inkflow-linux-386",
        ):
            self.assertIn(artifact, body)
        self.assertIn("`inkflow version`", body)

    def test_marks_prerelease_body(self):
        body = release.build_release_body("0.2.0-beta.1", True, "2026-12-21", "- 预览")
        self.assertIn("## Inkflow v0.2.0-beta.1", body)
        self.assertIn("- 发布类型：预览版本（Pre-release）", body)


if __name__ == "__main__":
    unittest.main()
