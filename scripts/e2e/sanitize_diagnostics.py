#!/usr/bin/env python3
"""Bounded, text-only sanitizer for Argo diagnostics artifacts.

This is conservative pattern-based redaction, not a proof that every secret is
identified. Binary, unreadable, oversized, linked, or otherwise unscannable
content is rejected rather than uploaded. Reports contain paths and generic
reasons only, never rejected content.
"""

import argparse
import json
import os
import re
from pathlib import Path

MAX_FILE_BYTES = 32 * 1024 * 1024
MAX_TOTAL_BYTES = 128 * 1024 * 1024
MAX_FILES = 512
REDACTED = "[REDACTED]"

KEY = r"(?:[A-Za-z0-9_.-]*(?:password|passwd|pwd|token|secret|credential|credentials|api[_-]?key|private[_-]?key|access[_-]?key|session[_-]?key|signing[_-]?key|encryption[_-]?key|auth[_-]?code|authorization[_-]?code)[A-Za-z0-9_.-]*|authorization|proxy-authorization|cookie|set-cookie)"
PRIVATE_BLOCK_RE = re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----", re.IGNORECASE | re.DOTALL)
BEARER_RE = re.compile(r"\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]+", re.IGNORECASE)
JWT_RE = re.compile(r"\beyJ[A-Za-z0-9_-]{2,}\.[A-Za-z0-9_-]{2,}\.[A-Za-z0-9_-]{2,}\b")
COOKIE_RE = re.compile(r"\b((?:cookie|set-cookie)\s*:\s*)([^\r\n]*)", re.IGNORECASE)
URL_USERINFO_RE = re.compile(r"([a-z][a-z0-9+.-]*://[^\s/:@]+:)([^\s/@]+)(@)", re.IGNORECASE)
QUOTED_SECRET_RE = re.compile(r"([\"']?" + KEY + r"[\"']?\s*[:=]\s*)([\"'])(.*?)(\2)", re.IGNORECASE | re.DOTALL)
UNQUOTED_SECRET_RE = re.compile(r"(" + KEY + r"\s*[:=]\s*)([^\s,;}&]+)", re.IGNORECASE)
XML_SECRET_RE = re.compile(
    r"(?P<open><(?P<tag>[A-Za-z0-9_.-]*(?:password|token|secret|credential)[A-Za-z0-9_.-]*)\b[^>]*>).*?(?P<close></(?P=tag)>)",
    re.IGNORECASE | re.DOTALL,
)
OPAQUE_RE = re.compile(r"(?<![A-Za-z0-9_/-])(?=[A-Za-z0-9_+/-]*[A-Za-z])(?=[A-Za-z0-9_+/-]*\d)[A-Za-z0-9_+/-]{32,}={0,2}(?![A-Za-z0-9_/-])")
UUID_RE = re.compile(r"[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}", re.IGNORECASE)
HEX_ID_RE = re.compile(r"(?:[a-f0-9]{40}|[a-f0-9]{64})", re.IGNORECASE)


def _redact_opaque(match):
    value = match.group(0)
    if HEX_ID_RE.fullmatch(value) or UUID_RE.fullmatch(value):
        return value
    return REDACTED


def _check_residuals(text):
    for pattern in (BEARER_RE, JWT_RE, PRIVATE_BLOCK_RE):
        if pattern.search(text):
            raise ValueError("credential-shaped content remains")
    for match in URL_USERINFO_RE.finditer(text):
        if match.group(2) != REDACTED:
            raise ValueError("credential-shaped URL remains")
    for match in QUOTED_SECRET_RE.finditer(text):
        if match.group(3) != REDACTED:
            raise ValueError("credential-shaped quoted value remains")
    for match in UNQUOTED_SECRET_RE.finditer(text):
        if match.group(2).strip("\"'") != REDACTED:
            raise ValueError("credential-shaped value remains")
    for match in XML_SECRET_RE.finditer(text):
        value = match.group(0)
        if not value.startswith(match.group("open") + REDACTED):
            raise ValueError("credential-shaped XML value remains")


def sanitize_text(text):
    text = PRIVATE_BLOCK_RE.sub(REDACTED, text)
    text = JWT_RE.sub(REDACTED, text)
    text = BEARER_RE.sub(lambda match: match.group(1) + " " + REDACTED, text)
    text = COOKIE_RE.sub(lambda match: match.group(1) + REDACTED, text)
    text = URL_USERINFO_RE.sub(lambda match: match.group(1) + REDACTED + match.group(3), text)
    text = QUOTED_SECRET_RE.sub(lambda match: match.group(1) + match.group(2) + REDACTED + match.group(2), text)
    text = XML_SECRET_RE.sub(lambda match: match.group("open") + REDACTED + match.group("close"), text)
    text = UNQUOTED_SECRET_RE.sub(lambda match: match.group(1) + REDACTED, text)
    text = OPAQUE_RE.sub(_redact_opaque, text)
    _check_residuals(text)
    return text


def _report_entry(path, status, reason):
    return {"path": str(path), "status": status, "reason": reason}


def sanitize_tree(source, destination):
    source = Path(source)
    destination = Path(destination)
    if not source.is_dir() or source.is_symlink():
        raise ValueError("input must be a real directory")
    source_resolved = source.resolve()
    destination_resolved = destination.resolve()
    if destination_resolved == source_resolved or source_resolved in destination_resolved.parents:
        raise ValueError("output must be outside the input directory")
    if destination.exists() and any(destination.iterdir()):
        raise ValueError("output directory must be empty")
    destination.mkdir(parents=True, exist_ok=True)

    report = []
    rejected = 0
    files = []
    for path in sorted(source.rglob("*")):
        relative = path.relative_to(source)
        if path.is_symlink():
            report.append(_report_entry(relative, "rejected", "symbolic link"))
            rejected += 1
        elif path.is_dir():
            continue
        elif not path.is_file():
            report.append(_report_entry(relative, "rejected", "not a regular file"))
            rejected += 1
        else:
            files.append((path, relative))

    if len(files) > MAX_FILES:
        for path, relative in files[MAX_FILES:]:
            report.append(_report_entry(relative, "rejected", "file count limit exceeded"))
            rejected += 1
        files = files[:MAX_FILES]

    total_bytes = 0
    for path, relative in files:
        try:
            size = path.stat().st_size
        except OSError:
            report.append(_report_entry(relative, "rejected", "stat failed"))
            rejected += 1
            continue
        if size > MAX_FILE_BYTES:
            report.append(_report_entry(relative, "rejected", "file size limit exceeded"))
            rejected += 1
            continue
        if total_bytes + size > MAX_TOTAL_BYTES:
            report.append(_report_entry(relative, "rejected", "total size limit exceeded"))
            rejected += 1
            continue
        total_bytes += size
        try:
            raw = path.read_bytes()
        except OSError:
            report.append(_report_entry(relative, "rejected", "read failed"))
            rejected += 1
            continue
        if b"\x00" in raw:
            report.append(_report_entry(relative, "rejected", "binary/NUL content"))
            rejected += 1
            continue
        try:
            text = raw.decode("utf-8")
        except UnicodeDecodeError:
            report.append(_report_entry(relative, "rejected", "invalid UTF-8"))
            rejected += 1
            continue
        try:
            sanitized = sanitize_text(text)
        except ValueError:
            report.append(_report_entry(relative, "rejected", "unresolved credential-shaped content"))
            rejected += 1
            continue
        target = destination / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(sanitized, encoding="utf-8")
        os.chmod(target, 0o600)
        report.append(_report_entry(relative, "sanitized", "text patterns redacted; review limitations"))

    report_document = {
        "filesSanitized": sum(1 for entry in report if entry["status"] == "sanitized"),
        "filesRejected": rejected,
        "limitations": "Pattern-based redaction only; not a proof that all secrets are detected. Review before sharing.",
        "files": report,
    }
    report_path = destination / "sanitization-report.json"
    report_path.write_text(json.dumps(report_document, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.chmod(report_path, 0o600)
    return 1 if rejected else 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True)
    parser.add_argument("--output", required=True)
    args = parser.parse_args()
    try:
        return sanitize_tree(args.input, args.output)
    except ValueError as error:
        print(str(error), file=os.sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
