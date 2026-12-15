#!/usr/bin/env python3
import json
import os
import sys
import tempfile
import unittest
import xml.etree.ElementTree as ET
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import sanitize_diagnostics as sanitizer


class SanitizeTextTests(unittest.TestCase):
    def test_failed_spec_and_immutable_identity_stay_readable(self):
        text = (
            "HA disruption HA(b): rollout restart under traffic\n"
            '"4" is not less than or equal to "2"\n'
            "HA(b): 4 failed requests during the rollout restart, over the error budget of 2\n"
            "candidateId=sha256:ad5b5113d80fd69566f02ad8e537f26854a658331d2a619d34abe0fb3bf654c6\n"
            "sourceSha=3726f49429282b6d23ffc2f7efacb8a110f70b9d\n"
            "argoUID=24a6bedd-0671-4ac6-b5ec-700f88cd87ca\n"
        )
        self.assertEqual(text, sanitizer.sanitize_text(text))

    def test_credential_shapes_are_redacted_without_losing_failure_context(self):
        secrets = [
            "header-secret", "json-secret", "env-secret", "cookie-secret",
            "db-secret", "refresh-secret", "xml-secret", "jwt-secret",
            "private-key-secret", "long-opaque-secret", "access-key-secret",
            "session-key-secret", "auth-code-secret",
        ]
        text = f'''Authorization: Bearer header-secret
{{"clientSecret":"json-secret","status":"ok"}}
INARI_KEYCLOAK_CLIENT_SECRET=env-secret
Cookie: session=cookie-secret
postgres://inari:db-secret@localhost:5432/inari
"refresh_token": "refresh-secret"
<password>xml-secret</password>
jwt=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.jwt-secret
-----BEGIN PRIVATE KEY-----
private-key-secret
-----END PRIVATE KEY-----
apiKey=long-opaque-secret-1234567890abcdefghijklmnop
accessKey=access-key-secret
sessionKey=session-key-secret
authorizationCode=auth-code-secret
HA(b): 4 failed requests during the rollout restart, over the error budget of 2
'''
        result = sanitizer.sanitize_text(text)
        for secret in secrets:
            self.assertNotIn(secret, result)
        self.assertIn("HA(b): 4 failed requests", result)
        self.assertIn('"status":"ok"', result)
        self.assertIn("[REDACTED]", result)

    def test_json_and_junit_remain_parseable(self):
        raw_json = '{"clientSecret":"json-secret","candidateId":"sha256:' + "a" * 64 + '"}'
        sanitized_json = json.loads(sanitizer.sanitize_text(raw_json))
        self.assertNotEqual("json-secret", sanitized_json["clientSecret"])
        self.assertEqual("sha256:" + "a" * 64, sanitized_json["candidateId"])

        raw_xml = '<testsuite><testcase name="HA(b)"><failure message="4 failed">HA(b): 4 failed requests</failure><password>xml-secret</password></testcase></testsuite>'
        root = ET.fromstring(sanitizer.sanitize_text(raw_xml))
        self.assertEqual("HA(b): 4 failed requests", root.find(".//failure").text)
        self.assertNotEqual("xml-secret", root.find(".//password").text)


class SanitizeTreeTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.source = Path(self.temp.name) / "raw"
        self.destination = Path(self.temp.name) / "sanitized"
        self.source.mkdir()

    def tearDown(self):
        self.temp.cleanup()

    def write(self, relative, content):
        path = self.source / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        if isinstance(content, bytes):
            path.write_bytes(content)
        else:
            path.write_text(content, encoding="utf-8")
        return path

    def test_rejects_binary_but_preserves_other_sanitized_evidence(self):
        secret = "header-secret"
        self.write("ginkgo.log", f"HA(b): failed\nAuthorization: Bearer {secret}\n")
        self.write("native.bin", b"\x00\xffbinary")
        result = sanitizer.sanitize_tree(self.source, self.destination)
        self.assertEqual(1, result)
        self.assertTrue((self.destination / "ginkgo.log").is_file())
        self.assertFalse((self.destination / "native.bin").exists())
        self.assertNotIn(secret, (self.destination / "ginkgo.log").read_text())
        report = (self.destination / "sanitization-report.json").read_text()
        self.assertNotIn(secret, report)
        self.assertIn("native.bin", report)

    def test_rejects_invalid_utf8(self):
        self.write("bad.log", b"\xff\xfe\x80")
        self.assertEqual(1, sanitizer.sanitize_tree(self.source, self.destination))
        self.assertFalse((self.destination / "bad.log").exists())

    def test_rejects_symlinks(self):
        target = self.write("target.log", "safe")
        link = self.source / "link.log"
        try:
            os.symlink(target, link)
        except (OSError, NotImplementedError):
            self.skipTest("symlinks unavailable")
        self.assertEqual(1, sanitizer.sanitize_tree(self.source, self.destination))
        self.assertFalse((self.destination / "link.log").exists())

    def test_rejects_oversize_file(self):
        original = sanitizer.MAX_FILE_BYTES
        sanitizer.MAX_FILE_BYTES = 16
        try:
            self.write("large.log", "x" * 17)
            self.assertEqual(1, sanitizer.sanitize_tree(self.source, self.destination))
            self.assertFalse((self.destination / "large.log").exists())
        finally:
            sanitizer.MAX_FILE_BYTES = original

    def test_rejects_excess_file_count(self):
        original = sanitizer.MAX_FILES
        sanitizer.MAX_FILES = 1
        try:
            self.write("one.log", "one")
            self.write("two.log", "two")
            self.assertEqual(1, sanitizer.sanitize_tree(self.source, self.destination))
        finally:
            sanitizer.MAX_FILES = original


if __name__ == "__main__":
    unittest.main()
