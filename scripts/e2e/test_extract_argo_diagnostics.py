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

    def write_workflow(self, summary_value=None, node_summary_value=None, include_top_level=True):
        if summary_value is None:
            summary_value = json.dumps(self.summary)
        parameters = [{"name": "candidate-json", "value": "unrelated-secret-value"}]
        if include_top_level:
            parameters.insert(0, {"name": "diagnostics-summary", "value": summary_value})
        exit_node = {"id": "exit-pod", "type": "Pod", "phase": "Succeeded", "templateName": "exit-handler", "secret": "do-not-copy"}
        if node_summary_value is not None:
            exit_node["outputs"] = {"parameters": [{"name": "diagnostics-summary", "value": node_summary_value}]}
        document = {
            "metadata": {"name": "e2e-stack-test", "uid": "uid-123", "labels": {"secret": "do-not-copy"}},
            "status": {
                "phase": "Failed",
                "outputs": {"parameters": parameters},
                "nodes": {
                    "failed-pod": {"id": "failed-pod", "type": "Pod", "phase": "Failed", "templateName": "ginkgo", "secret": "do-not-copy"},
                    "exit-pod": exit_node,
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

    def test_generation_fallback_context_is_bounded_and_never_failed_spec_evidence(self):
        fallback = dict(self.summary)
        fallback.update({
            "generationError": True,
            "failedSpecEvidence": False,
            "generationContext": {
                "generatorExitCode": 126,
                "pythonAvailable": "true",
                "scriptAvailable": "false",
                "junitDirectoryAvailable": "true",
                "outputDirectoryAvailable": "true",
                "outputDirectoryWritable": "true",
                "errorClass": "script-unavailable",
                "rawException": "do-not-copy",
            },
        })
        self.write_workflow(node_summary_value=json.dumps(fallback), include_top_level=False)
        result = extractor.extract_reduced(self.workflow, self.output)
        self.assertFalse(result["diagnosticsSummary"]["failedSpecEvidence"])
        self.assertEqual(126, result["diagnosticsSummary"]["generationContext"]["generatorExitCode"])
        self.assertEqual("script-unavailable", result["diagnosticsSummary"]["generationContext"]["errorClass"])
        self.assertNotIn("rawException", result["diagnosticsSummary"]["generationContext"])
        self.assertNotIn("do-not-copy", json.dumps(result))

    def test_oversize_or_invalid_summary_is_excluded(self):
        self.write_workflow("x" * 40000)
        result = extractor.extract_reduced(self.workflow, self.output)
        self.assertIsNone(result["diagnosticsSummary"])
        self.assertEqual("invalid-summary", result["diagnosticsSummaryError"])
        self.assertNotIn("x" * 1000, json.dumps(result))

    def test_node_scoped_summary_is_used_without_top_level_outputs(self):
        self.write_workflow(node_summary_value=json.dumps(self.summary), include_top_level=False)
        result = extractor.extract_reduced(self.workflow, self.output)
        self.assertEqual("rollout", result["diagnosticsSummary"]["failedTests"][0]["name"])
        self.assertNotIn("unrelated-secret-value", json.dumps(result))

    def test_identical_top_level_and_node_summary_is_supported(self):
        encoded = json.dumps(self.summary, sort_keys=True)
        self.write_workflow(summary_value=encoded, node_summary_value=encoded)
        result = extractor.extract_reduced(self.workflow, self.output)
        self.assertEqual("rollout", result["diagnosticsSummary"]["failedTests"][0]["name"])

    def test_conflicting_top_level_and_node_summary_fails_closed(self):
        other = dict(self.summary)
        other["runOutcome"] = "Succeeded"
        self.write_workflow(summary_value=json.dumps(self.summary), node_summary_value=json.dumps(other))
        result = extractor.extract_reduced(self.workflow, self.output)
        self.assertIsNone(result["diagnosticsSummary"])
        self.assertEqual("conflicting-summary", result["diagnosticsSummaryError"])

    def test_malformed_node_summary_fails_closed(self):
        self.write_workflow(node_summary_value='{"schemaVersion":1,"runId":', include_top_level=False)
        result = extractor.extract_reduced(self.workflow, self.output)
        self.assertIsNone(result["diagnosticsSummary"])
        self.assertEqual("invalid-summary", result["diagnosticsSummaryError"])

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
