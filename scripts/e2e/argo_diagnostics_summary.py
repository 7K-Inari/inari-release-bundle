#!/usr/bin/env python3
"""Generate bounded, sanitized diagnostics from onExit JUnit artifacts."""

import argparse
import json
import xml.etree.ElementTree as ET
from pathlib import Path

from sanitize_diagnostics import sanitize_text

MAX_FAILURES = 10
MAX_MESSAGE_CHARS = 512
MAX_OUTPUT_BYTES = 32768
MAX_SUITES = 32


def _suite_name(filename):
    exact = {
        "ginkgo-junit.xml": "ginkgo",
        "chainsaw-junit.xml": "chainsaw",
        "apischema-junit.xml": "apischema",
        "fuzz-junit.xml": "fuzz",
        "upgrade-junit.xml": "upgrade",
        "playwright-junit-1-2.xml": "playwright-1-2",
        "playwright-junit-2-2.xml": "playwright-2-2",
        "k6-permissions-cache-junit.xml": "k6-permissions-cache",
        "k6-login-storm-junit.xml": "k6-login-storm",
        "k6-provisioning-outbox-junit.xml": "k6-provisioning-outbox",
        "run-outcome.xml": "run-outcome",
    }
    if filename in exact:
        return exact[filename]
    if filename.startswith("chaos-") and filename.endswith("-junit.xml"):
        return "chaos." + filename[len("chaos-"):-len("-junit.xml")]
    return filename.removesuffix(".xml").removesuffix("-junit")


def _message(element):
    message = (element.get("message") or "").strip()
    body = (element.text or "").strip()
    if body and body != message:
        message = (message + "\n" + body).strip()
    try:
        message = sanitize_text(message)
    except ValueError:
        return None, "rejected"
    if len(message) > MAX_MESSAGE_CHARS:
        return message[:MAX_MESSAGE_CHARS], "truncated"
    return message, "sanitized"


def generate_summary(junit_dir, output, run_id, run_outcome, candidate_id, lock_hash):
    suites = []
    failed_tests = []
    total_failures = 0
    for path in sorted(Path(junit_dir).glob("*.xml"), key=lambda item: item.name):
        suite_name = _suite_name(path.name)
        try:
            root = ET.parse(path).getroot()
        except (ET.ParseError, OSError):
            suites.append({"name": suite_name, "parseError": True})
            continue
        testcases = list(root.iter("testcase"))
        failures = [case for case in testcases if case.find("failure") is not None]
        errors = [case for case in testcases if case.find("error") is not None]
        skipped = [case for case in testcases if case.find("skipped") is not None]
        suites.append({
            "name": suite_name,
            "tests": len(testcases),
            "failures": len(failures),
            "errors": len(errors),
            "skipped": len(skipped),
        })
        for case in failures + errors:
            for kind in ("failure", "error"):
                element = case.find(kind)
                if element is None:
                    continue
                message, status = _message(element)
                failed_tests.append({
                    "suite": suite_name,
                    "classname": case.get("classname") or "",
                    "name": case.get("name") or "",
                    "kind": kind,
                    "message": message,
                    "messageStatus": status,
                })

    suites.sort(key=lambda suite: suite["name"])
    failed_tests.sort(key=lambda failed: (
        failed["suite"], failed["classname"], failed["name"], failed["kind"], failed["message"] or "",
    ))
    total_failures = len(failed_tests)
    omitted_suites = max(0, len(suites) - MAX_SUITES)
    suites = suites[:MAX_SUITES]
    omitted_failures = max(0, total_failures - MAX_FAILURES)
    failed_tests = failed_tests[:MAX_FAILURES]
    truncated = omitted_suites > 0 or omitted_failures > 0 or any(
        failed["messageStatus"] in ("truncated", "rejected") for failed in failed_tests
    )
    document = {
        "schemaVersion": 1,
        "runId": run_id,
        "runOutcome": run_outcome,
        "candidateId": candidate_id,
        "lockHash": lock_hash,
        "suites": suites,
        "failedTests": failed_tests,
        "truncated": truncated,
        "omittedFailures": omitted_failures,
        "omittedSuites": omitted_suites,
    }

    def encoded():
        return (json.dumps(document, sort_keys=True, indent=2) + "\n").encode("utf-8")

    payload = encoded()
    while len(payload) > MAX_OUTPUT_BYTES and document["failedTests"]:
        document["failedTests"].pop()
        document["omittedFailures"] += 1
        document["truncated"] = True
        payload = encoded()
    if len(payload) > MAX_OUTPUT_BYTES:
        document["suites"] = []
        document["failedTests"] = []
        document["truncated"] = True
        document["outputTruncated"] = True
        payload = encoded()
    output = Path(output)
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_bytes(payload)
    return document


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--junit-dir", required=True)
    parser.add_argument("--output", required=True)
    parser.add_argument("--run-id", required=True)
    parser.add_argument("--run-outcome", required=True)
    parser.add_argument("--candidate-id", required=True)
    parser.add_argument("--lock-hash", required=True)
    args = parser.parse_args()
    generate_summary(args.junit_dir, args.output, args.run_id, args.run_outcome, args.candidate_id, args.lock_hash)


if __name__ == "__main__":
    main()
