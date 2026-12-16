#!/usr/bin/env python3
import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import extract_argo_diagnostics as extractor


class ExtractionTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.workflow = Path(self.temp.name) / "workflow.json"
        self.output = Path(self.temp.name) / "reduced.json"
        self.summary = {
            "schemaVersion": 1,
            "runId": "uid-123",
            "runOutcome": "Failed",
            "candidateId": "sha256:" + "a" * 64,
            "lockHash": "sha256:" + "b" * 64,
            "suites": [{"name": "ginkgo", "tests": 1, "failures": 1, "errors": 0, "skipped": 0}],
            "failedTests": [{"suite": "ginkgo", "classname": "HA", "name": "rollout", "message": "HA(b): failed", "messageStatus": "sanitized"}],
            "truncated": False,
            "omittedFailures": 0,
        }

    def tearDown(self):
        self.temp.cleanup()

    def write_workflow(self, summary_value=None):
        if summary_value is None:
            summary_value = json.dumps(self.summary)
        document = {
            "metadata": {"name": "e2e-stack-test", "uid": "uid-123", "labels": {"secret": "do-not-copy"}},
            "status": {
                "phase": "Failed",
                "outputs": {"parameters": [
                    {"name": "diagnostics-summary", "value": summary_value},
                    {"name": "candidate-json", "value": "unrelated-secret-value"},
                ]},
                "nodes": {
                    "failed-pod": {"id": "failed-pod", "type": "Pod", "phase": "Failed", "templateName": "ginkgo", "secret": "do-not-copy"},
                    "exit-pod": {"id": "exit-pod", "type": "Pod", "phase": "Succeeded", "templateName": "exit-handler", "secret": "do-not-copy"},
                    "other-pod": {"id": "other-pod", "type": "Pod", "phase": "Succeeded", "templateName": "playwright", "secret": "do-not-copy"},
                },
            },
        }
        self.workflow.write_text(json.dumps(document), encoding="utf-8")

    def test_only_reduced_nodes_and_explicit_summary_are_emitted(self):
        self.write_workflow()
        result = extractor.extract_reduced(self.workflow, self.output)
        self.assertEqual("e2e-stack-test", result["workflowName"])
        self.assertEqual("uid-123", result["workflowUid"])
        self.assertEqual("Failed", result["phase"])
        self.assertEqual(["exit-pod", "failed-pod"], sorted(node["id"] for node in result["nodes"]))
        self.assertEqual("rollout", result["diagnosticsSummary"]["failedTests"][0]["name"])
        serialized = json.dumps(result)
        self.assertNotIn("unrelated-secret-value", serialized)
        self.assertNotIn("do-not-copy", serialized)
        self.assertNotIn("candidate-json", serialized)
        self.assertNotIn("parameters", serialized)
        self.assertLessEqual(len(self.output.read_bytes()), 65536)

    def test_oversize_or_invalid_summary_is_excluded(self):
        self.write_workflow("x" * 40000)
        result = extractor.extract_reduced(self.workflow, self.output)
        self.assertIsNone(result["diagnosticsSummary"])
        self.assertEqual("invalid-summary", result["diagnosticsSummaryError"])
        self.assertNotIn("x" * 1000, json.dumps(result))

    def test_missing_summary_is_explicit_not_raw_fallback(self):
        self.write_workflow()
        document = json.loads(self.workflow.read_text())
        document["status"]["outputs"]["parameters"] = []
        self.workflow.write_text(json.dumps(document), encoding="utf-8")
        result = extractor.extract_reduced(self.workflow, self.output)
        self.assertIsNone(result["diagnosticsSummary"])
        self.assertEqual("missing-summary", result["diagnosticsSummaryError"])
        self.assertNotIn("unrelated-secret-value", json.dumps(result))


if __name__ == "__main__":
    unittest.main()
