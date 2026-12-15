"""Contract tests for run-owned fuzz-tenant plan-limit setup."""

import io
import json
import os
from pathlib import Path
import unittest
from unittest.mock import patch
from urllib.error import HTTPError


class FakeResponse:
    def __init__(self, payload=None, status=200) -> None:
        self.status = status
        self.body = io.BytesIO(json.dumps(payload).encode() if payload is not None else b"")

    def __enter__(self):
        return self

    def __exit__(self, *_args) -> None:
        self.body.close()

    def read(self) -> bytes:
        return self.body.read()


@patch.dict(
    os.environ,
    {
        "E2E_BASE_DOMAIN": "inari.example.test",
        "E2E_FUZZ_ORG": "e2e-run-fuzz",
        "E2E_KC_URL": "https://auth.example.test",
        "SEED_KC_ADMIN_CLIENT_SECRET": "admin-secret",
    },
    clear=True,
)
class EnsurePlanLimitsContract(unittest.TestCase):
    def responses(self, organization):
        return [
            FakeResponse({"organization": {"keycloakOrgId": "kc-1"}}),
            FakeResponse({"access_token": "admin-token"}),
            FakeResponse(organization),
            FakeResponse(),
        ]

    @patch("scripts.e2e.fuzz.ensure_plan_limits.urlopen")
    def test_missing_plan_adds_only_unlimited_attribute(self, mocked) -> None:
        from scripts.e2e.fuzz import ensure_plan_limits

        mocked.side_effect = self.responses(
            {"id": "kc-1", "name": "e2e-run-fuzz", "attributes": {"unrelated": ["keep"]}}
        )
        self.assertEqual(ensure_plan_limits.ensure_plan_limits("user-token"), "created")
        requests = [call.args[0] for call in mocked.call_args_list]
        self.assertEqual([request.get_method() for request in requests], ["GET", "POST", "GET", "PUT"])
        token = requests[1]
        self.assertEqual(token.data, b"grant_type=client_credentials&client_id=inari-platform-admin&client_secret=admin-secret")
        put = requests[-1]
        body = json.loads(put.data)
        self.assertEqual(body["id"], "kc-1")
        self.assertEqual(body["attributes"]["unrelated"], ["keep"])
        self.assertEqual(body["attributes"]["inari.plan.limits.v1"], ['{"allFeatures":true}'])
        self.assertEqual(put.headers["Authorization"], "Bearer admin-token")

    @patch("scripts.e2e.fuzz.ensure_plan_limits.urlopen")
    def test_existing_plan_is_authoritative(self, mocked) -> None:
        from scripts.e2e.fuzz import ensure_plan_limits

        mocked.side_effect = self.responses(
            {"id": "kc-1", "attributes": {"inari.plan.limits.v1": ['{"maxClusters":0}']}}
        )[:3]
        self.assertEqual(ensure_plan_limits.ensure_plan_limits("user-token"), "existing")
        self.assertEqual(mocked.call_count, 3)
        self.assertNotIn("PUT", [call.args[0].get_method() for call in mocked.call_args_list])

    @patch("scripts.e2e.fuzz.ensure_plan_limits.urlopen")
    def test_transient_tenant_lookup_forbidden_is_retried(self, mocked) -> None:
        from scripts.e2e.fuzz import ensure_plan_limits

        mocked.side_effect = [
            HTTPError("https://inari.example.test/api/v1/tenants/e2e-run-fuzz", 403, "sync lag", {}, None),
            *self.responses({"id": "kc-1", "attributes": {"inari.plan.limits.v1": ['{"allFeatures":true}']}})[:3],
        ]
        with patch("time.sleep") as sleep:
            try:
                outcome = ensure_plan_limits.ensure_plan_limits("user-token")
            except RuntimeError as error:
                self.fail(f"transient tenant lookup was not retried: {error}")
        self.assertEqual(outcome, "existing")
        sleep.assert_called_once_with(2)

    def test_runner_invokes_plan_limit_setup(self) -> None:
        runner = Path(__file__).with_name("run.sh").read_text()
        self.assertIn('ensure_plan_limits.py', runner)


if __name__ == "__main__":
    unittest.main()
