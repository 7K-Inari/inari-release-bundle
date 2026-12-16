#!/usr/bin/env python3
import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import argo_diagnostics_summary as summary


class SummaryTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.junit = Path(self.temp.name) / "junit"
        self.junit.mkdir()
        self.output = Path(self.temp.name) / "summary.json"

    def tearDown(self):
        self.temp.cleanup()

    def write(self, name, text):
        (self.junit / name).write_text(text, encoding="utf-8")

    def generate(self):
        return summary.generate_summary(
            self.junit, self.output, "uid-123", "Failed",
            "sha256:" + "a" * 64, "sha256:" + "b" * 64,
        )

    def test_failed_junit_becomes_bounded_usable_deterministic_summary(self):
        self.write("ginkgo-junit.xml", '''<testsuite name="ginkgo" tests="2" failures="1">
          <testcase classname="HA" name="rollout"><failure message="4 failed">HA(b): 4 failed requests during rollout</failure></testcase>
          <testcase classname="HA" name="migration"/>
        </testsuite>''')
        self.write("playwright-junit-1-2.xml", '''<testsuites><testsuite name="ui" tests="1" failures="1">
          <testcase classname="console" name="login"><error message="500">login failed</error></testcase>
        </testsuite></testsuites>''')
        first = self.generate()
        second = self.generate()
        self.assertEqual(first, second)
        self.assertEqual("Failed", first["runOutcome"])
        self.assertEqual(2, len(first["failedTests"]))
        ginkgo = next(item for item in first["failedTests"] if item["suite"] == "ginkgo")
        self.assertEqual("rollout", ginkgo["name"])
        self.assertIn("HA(b): 4 failed requests", ginkgo["message"])
        self.assertEqual("Failed", first["runOutcome"])
        counts = {suite["name"]: suite for suite in first["suites"]}
        self.assertEqual(2, counts["ginkgo"]["tests"])
        self.assertEqual(1, counts["ginkgo"]["failures"])
        self.assertEqual(1, counts["playwright-1-2"]["errors"])
        self.assertLessEqual(len(self.output.read_bytes()), summary.MAX_OUTPUT_BYTES)

    def test_sensitive_messages_are_sanitized_and_oversize_is_bounded(self):
        secret = "Bearer very-secret-token"
        self.write("ginkgo-junit.xml", '<testsuite><testcase classname="HA" name="rollout"><failure message="failed">HA(b): failed Authorization: ' + secret + '</failure></testcase></testsuite>')
        for index in range(15):
            self.write(f"extra-{index}.xml", f'<testsuite><testcase classname="suite{index}" name="failure{index}"><failure message="failed">{"x" * 700}</failure></testcase></testsuite>')
        result = self.generate()
        self.assertEqual(summary.MAX_FAILURES, len(result["failedTests"]))
        self.assertTrue(result["truncated"])
        self.assertGreater(result["omittedFailures"], 0)
        self.assertNotIn(secret, json.dumps(result))
        for failed in result["failedTests"]:
            self.assertLessEqual(len(failed["message"] or ""), summary.MAX_MESSAGE_CHARS)
        self.assertLessEqual(len(self.output.read_bytes()), summary.MAX_OUTPUT_BYTES)

    def test_unresolvable_message_is_omitted_not_emitted(self):
        self.write("ginkgo-junit.xml", '<testsuite><testcase classname="HA" name="rollout"><failure message="failed">sensitive-message</failure></testcase></testsuite>')
        with mock.patch.object(summary, "sanitize_text", side_effect=ValueError("unresolved")):
            result = self.generate()
        self.assertEqual("rejected", result["failedTests"][0]["messageStatus"])
        self.assertIsNone(result["failedTests"][0]["message"])
        self.assertNotIn("sensitive-message", json.dumps(result))

    def test_invalid_xml_is_bounded_parse_error_not_raw_content(self):
        self.write("ginkgo-junit.xml", '<testsuite><testcase></testsuite>')
        result = self.generate()
        self.assertTrue(result["suites"][0]["parseError"])
        self.assertNotIn("<testsuite>", json.dumps(result))


if __name__ == "__main__":
    unittest.main()
