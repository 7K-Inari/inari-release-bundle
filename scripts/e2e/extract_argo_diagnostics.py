#!/usr/bin/env python3
"""Extract only reduced node identity/phase and diagnostics-summary output."""

import argparse
import json
from pathlib import Path

MAX_INPUT_BYTES = 8 * 1024 * 1024
MAX_SUMMARY_BYTES = 32768
MAX_OUTPUT_BYTES = 65536
MAX_NODES = 32

SUMMARY_KEYS = {
    "schemaVersion", "runId", "runOutcome", "candidateId", "lockHash",
    "suites", "failedTests", "truncated", "omittedFailures", "omittedSuites",
    "outputTruncated", "generationError", "generationContext", "failedSpecEvidence",
}
SUITE_KEYS = {"name", "tests", "failures", "errors", "skipped", "parseError"}
FAILED_TEST_KEYS = {"suite", "classname", "name", "kind", "message", "messageStatus"}
GENERATION_CONTEXT_KEYS = {
    "generatorExitCode", "pythonAvailable", "scriptAvailable",
    "junitDirectoryAvailable", "outputDirectoryAvailable", "outputDirectoryWritable", "errorClass",
}


def _allowlisted_summary(value):
    if not isinstance(value, dict) or value.get("schemaVersion") != 1:
        return None
    summary = {key: value[key] for key in SUMMARY_KEYS if key in value}
    suites = value.get("suites", [])
    failed_tests = value.get("failedTests", [])
    if not isinstance(suites, list) or not isinstance(failed_tests, list):
        return None
    summary["suites"] = [
        {key: suite[key] for key in SUITE_KEYS if key in suite}
        for suite in suites if isinstance(suite, dict)
    ]
    summary["failedTests"] = [
        {key: failed[key] for key in FAILED_TEST_KEYS if key in failed}
        for failed in failed_tests if isinstance(failed, dict)
    ]
    if isinstance(value.get("generationContext"), dict):
        summary["generationContext"] = {
            key: value["generationContext"][key]
            for key in GENERATION_CONTEXT_KEYS if key in value["generationContext"]
        }
    return summary


def extract_reduced(workflow_path, output_path):
    path = Path(workflow_path)
    if path.stat().st_size > MAX_INPUT_BYTES:
        raise ValueError("workflow input exceeds safe bound")
    workflow = json.loads(path.read_text(encoding="utf-8"))
    metadata = workflow.get("metadata", {})
    status = workflow.get("status", {})
    nodes = []
    for node_id, node in sorted((status.get("nodes") or {}).items()):
        if not isinstance(node, dict) or node.get("type") != "Pod":
            continue
        phase = node.get("phase")
        template_name = node.get("templateName")
        if phase not in ("Failed", "Error") and template_name != "exit-handler":
            continue
        nodes.append({"id": node.get("id") or node_id, "phase": phase, "templateName": template_name})

    parameters = (status.get("outputs") or {}).get("parameters") or []
    summary_values = [entry.get("value") for entry in parameters if entry.get("name") == "diagnostics-summary"]
    for node in (status.get("nodes") or {}).values():
        if not isinstance(node, dict) or node.get("templateName") != "exit-handler":
            continue
        node_parameters = (node.get("outputs") or {}).get("parameters") or []
        summary_values.extend(entry.get("value") for entry in node_parameters if entry.get("name") == "diagnostics-summary")

    diagnostics_summary = None
    diagnostics_error = None
    if not summary_values:
        diagnostics_error = "missing-summary"
    elif any(value != summary_values[0] for value in summary_values[1:]):
        diagnostics_error = "conflicting-summary"
    else:
        raw = summary_values[0]
        try:
            if isinstance(raw, str) and len(raw.encode("utf-8")) > MAX_SUMMARY_BYTES:
                raise ValueError("summary too large")
            value = json.loads(raw) if isinstance(raw, str) else raw
            diagnostics_summary = _allowlisted_summary(value)
            if diagnostics_summary is None:
                raise ValueError("invalid summary")
        except (ValueError, TypeError, json.JSONDecodeError):
            diagnostics_error = "invalid-summary"

    nodes_truncated = len(nodes) > MAX_NODES
    document = {
        "schemaVersion": 1,
        "workflowName": metadata.get("name") or "",
        "workflowUid": metadata.get("uid") or "",
        "phase": status.get("phase") or "",
        "nodes": nodes[:MAX_NODES],
        "diagnosticsSummary": diagnostics_summary,
    }
    if nodes_truncated:
        document["nodesTruncated"] = True
    if diagnostics_error:
        document["diagnosticsSummary"] = None
        document["diagnosticsSummaryError"] = diagnostics_error
    payload = (json.dumps(document, sort_keys=True, indent=2) + "\n").encode("utf-8")
    if len(payload) > MAX_OUTPUT_BYTES:
        document["diagnosticsSummary"] = None
        document["diagnosticsSummaryError"] = "output-too-large"
        payload = (json.dumps(document, sort_keys=True, indent=2) + "\n").encode("utf-8")
    output_path = Path(output_path)
    output_path.parent.mkdir(parents=True, exist_ok=True)
    output_path.write_bytes(payload)
    return document


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True)
    parser.add_argument("--output", required=True)
    args = parser.parse_args()
    extract_reduced(args.input, args.output)


if __name__ == "__main__":
    main()
