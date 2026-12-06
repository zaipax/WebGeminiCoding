"""Synthetic tests for the publication guard; never inspect a real account."""
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("publication", Path(__file__).with_name("check-publication.py"))
publication = importlib.util.module_from_spec(spec)
spec.loader.exec_module(publication)


class PublicationTests(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.repo = Path(self.directory.name)
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.name", "Example Contributor")
        self.git("config", "user.email", "example@users.noreply.github.com")

    def git(self, *args):
        return subprocess.check_output(["git", "-C", str(self.repo), *args], stderr=subprocess.DEVNULL)

    def commit(self):
        self.git("add", ".")
        self.git("commit", "-q", "-m", "Synthetic test commit")

    def test_clean_public_tree(self):
        (self.repo / "README.md").write_text("Public example project\n", encoding="utf-8")
        self.commit()
        self.assertEqual(publication.check(self.repo, "HEAD")["findings"], [])

    def test_removed_private_content_remains_detectable_in_history(self):
        private_path = "C:/Users/" + "example-person/private"
        (self.repo / "removed.md").write_text(private_path, encoding="utf-8")
        self.commit()
        self.git("rm", "-q", "removed.md")
        (self.repo / "README.md").write_text("Clean tip\n", encoding="utf-8")
        self.commit()
        report = publication.check(self.repo, "HEAD")
        self.assertTrue(any(item["category"] == "personal_windows_home" for item in report["findings"]))
        self.assertNotIn(private_path, json.dumps(report))

    def test_commit_identity_and_runtime_files(self):
        self.git("config", "user.email", "developer@example.invalid")
        (self.repo / "secrets.json").write_text('{"example":"synthetic-only"}', encoding="utf-8")
        self.commit()
        result = subprocess.run([sys.executable, str(Path(__file__).with_name("check-publication.py")), "--repo", str(self.repo)], capture_output=True, text=True)
        self.assertEqual(result.returncode, 1)
        categories = {item["category"] for item in json.loads(result.stdout)["findings"]}
        self.assertIn("runtime_or_credential_file", categories)
        self.assertIn("non_public_commit_identity", categories)
        self.assertNotIn("developer@example.invalid", result.stdout)


if __name__ == "__main__":
    unittest.main()
