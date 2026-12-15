"""Ensure the run-owned fuzz tenant has an OSS plan document (stdlib only)."""

import json
import os
from urllib.error import HTTPError, URLError
from urllib.parse import quote, urlencode
from urllib.request import Request, urlopen


PLAN_LIMITS_ATTRIBUTE = "inari.plan.limits.v1"
UNLIMITED_PLAN = '{"allFeatures":true}'


def _required(name: str) -> str:
    value = os.environ.get(name, "")
    if not value:
        raise RuntimeError(f"{name} is required")
    return value


def _fetch(request: Request):
    """Return a decoded JSON value without logging bodies or credentials."""
    try:
        with urlopen(request, timeout=15) as response:
            status = response.status
            raw = response.read()
    except HTTPError as error:
        status = error.code
        error.close()
        raw = b""
    except URLError as error:
        raise RuntimeError(f"plan-limit setup request failed: {error.reason}") from None
    if status < 200 or status >= 300:
        raise RuntimeError(f"{request.get_method()} {request.full_url} failed: HTTP {status}")
    return json.loads(raw) if raw else None


def ensure_plan_limits(user_token: str) -> str:
    slug = _required("E2E_FUZZ_ORG")
    kc_base = _required("E2E_KC_URL").rstrip("/")
    token_request = Request(
        f"{kc_base}/realms/inari/protocol/openid-connect/token",
        data=urlencode(
            {
                "grant_type": "client_credentials",
                "client_id": "inari-platform-admin",
                "client_secret": _required("SEED_KC_ADMIN_CLIENT_SECRET"),
            }
        ).encode(),
        headers={"content-type": "application/x-www-form-urlencoded"},
        method="POST",
    )
    token = (_fetch(token_request) or {}).get("access_token", "")
    if not token:
        raise RuntimeError("Keycloak admin token response carries no access_token")

    admin_auth = {"Authorization": f"Bearer {token}"}
    organizations_request = Request(
        f"{kc_base}/admin/realms/inari/organizations?{urlencode({'search': slug})}",
        headers=admin_auth,
        method="GET",
    )
    organizations = _fetch(organizations_request) or []
    org_id = next(
        (str(organization.get("id", "")) for organization in organizations
         if organization.get("alias") == slug and organization.get("id")),
        "",
    )
    if not org_id:
        raise RuntimeError("Keycloak admin lookup found no exact fuzz-tenant alias")

    org_path = f"{kc_base}/admin/realms/inari/organizations/{quote(org_id, safe='')}"
    org_request = Request(org_path, headers=admin_auth, method="GET")
    org = _fetch(org_request)
    if not isinstance(org, dict):
        raise RuntimeError("Keycloak organization response is not an object")
    attributes = org.get("attributes") or {}
    if not isinstance(attributes, dict):
        raise RuntimeError("Keycloak organization attributes are not an object")
    for value in attributes.get(PLAN_LIMITS_ATTRIBUTE, []):
        if str(value).strip():
            return "existing"

    # Keycloak organization updates replace the full representation.
    attributes[PLAN_LIMITS_ATTRIBUTE] = [UNLIMITED_PLAN]
    org["attributes"] = attributes
    put = Request(
        org_path,
        data=json.dumps(org).encode(),
        headers={**admin_auth, "content-type": "application/json"},
        method="PUT",
    )
    _fetch(put)
    return "created"


if __name__ == "__main__":
    outcome = ensure_plan_limits(_required("E2E_TOKEN"))
    print(f"fuzz: tenant {os.environ['E2E_FUZZ_ORG']} plan limits {outcome}")
