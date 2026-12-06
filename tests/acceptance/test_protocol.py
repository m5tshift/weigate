"""Verify tests/acceptance/protocol.md covers every SRS 8 test and deploy with exact results."""
import json
import os
import re
import unittest
import urllib.parse

import collect

HERE = os.path.dirname(os.path.abspath(__file__))
PROTOCOL_PATH = os.path.join(HERE, "protocol.md")
RESULTS_DIR = os.path.join(HERE, "results")
SCREENSHOTS_DIR = os.path.join(HERE, "screenshots")

EXPECTED_IDS = list(collect.THRESHOLDS.keys())


def parse_sections(markdown_text):
    """Return mapping of test_id -> section text for every `### <id> ...` heading."""
    sections = {}
    matches = list(re.finditer(r"^### (\S+).*$", markdown_text, flags=re.MULTILINE))
    for i, m in enumerate(matches):
        test_id = m.group(1)
        start = m.start()
        end = matches[i + 1].start() if i + 1 < len(matches) else len(markdown_text)
        sections[test_id] = markdown_text[start:end]
    return sections


class ProtocolTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with open(PROTOCOL_PATH, encoding="utf-8") as f:
            cls.text = f.read()
        cls.sections = parse_sections(cls.text)

    def test_all_tests_present(self):
        for test_id in EXPECTED_IDS:
            with self.subTest(id=test_id):
                self.assertIn(test_id, self.sections, f"missing section for {test_id} in protocol.md")

    def test_results_match_json_exactly(self):
        for test_id in EXPECTED_IDS:
            with self.subTest(id=test_id):
                result_path = os.path.join(RESULTS_DIR, f"{test_id}.json")
                self.assertTrue(os.path.isfile(result_path), f"missing {result_path}")
                with open(result_path, encoding="utf-8") as f:
                    data = json.load(f)
                self.assertEqual(data["id"], test_id)
                if collect.THRESHOLDS[test_id]:
                    self.assertEqual(data["status"], collect.status(test_id, data["metrics"]))

                section = self.sections[test_id]
                self.assertIn(f"`{data['status']}`", section)
                self.assertIn(f"`{data['date']}`", section)
                self.assertIn(f"`{data['commit']}`", section)
                self.assertIn(data["summary"], section)
                for key, value in data["metrics"].items():
                    self.assertIn(f"`{key}`", section)
                    self.assertIn(f"`{value}`", section)

    def test_relative_links_exist(self):
        links = re.findall(r"\[[^\]]+\]\(([^)]+)\)", self.text)
        self.assertGreater(len(links), 0)
        for target in links:
            if target.startswith("#") or target.startswith("http://") or target.startswith("https://"):
                continue
            path_part = urllib.parse.unquote(target.split("#", 1)[0])
            resolved = os.path.normpath(os.path.join(HERE, path_part))
            with self.subTest(link=target):
                self.assertTrue(os.path.exists(resolved), f"broken link {target} -> {resolved}")

    def test_all_screenshots_referenced(self):
        for name in sorted(os.listdir(SCREENSHOTS_DIR)):
            if not name.endswith(".png"):
                continue
            with self.subTest(screenshot=name):
                self.assertIn(f"screenshots/{name}", self.text, f"unreferenced screenshot {name}")


if __name__ == "__main__":
    unittest.main()
