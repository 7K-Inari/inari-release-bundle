#!/usr/bin/env python3
"""Strict fake curl for the rendered Keycloak client-setup Job.

Only the reviewed Admin API paths are accepted. Role mappings are stateful JSON
files, so the test proves exact revocations and detects unrelated API calls.
"""
import json
import os
import sys
from urllib.parse import parse_qs, urlsplit

STATE_PATH = os.environ["FAKE_STATE"]
CALL_LOG = os.environ["FAKE_CALLS"]
with open(STATE_PATH, encoding="utf-8") as handle:
    state = json.load(handle)

args = sys.argv[1:]
method = args[args.index("-X") + 1] if "-X" in args else "GET"
data = args[args.index("-d") + 1] if "-d" in args else None
output = args[args.index("-o") + 1] if "-o" in args else None
write_out = args[args.index("-w") + 1] if "-w" in args else ""
url = next(arg for arg in args if arg.startswith("http://") or arg.startswith("https://"))
parsed = urlsplit(url)
path = parsed.path
query = parse_qs(parsed.query)


def record():
    with open(CALL_LOG, encoding="utf-8") as handle:
        calls = json.load(handle)
    call = {"method": method, "path": path}
    if method == "DELETE":
        call["payload"] = json.loads(data) if data else None
    calls.append(call)
    with open(CALL_LOG, "w", encoding="utf-8") as handle:
        json.dump(calls, handle, indent=2)


def save():
    with open(STATE_PATH, "w", encoding="utf-8") as handle:
        json.dump(state, handle, indent=2)


def respond(payload=None, status=200):
    record()
    if payload is None:
        body = b""
    elif path == "/admin/realms/master/users/sa-provisioner/role-mappings/realm":
        body = json.dumps(payload, indent=2).encode()
    else:
        body = json.dumps(payload, separators=(",", ":")).encode()
    if output:
        with open(output, "wb") as handle:
            handle.write(body)
    else:
        sys.stdout.buffer.write(body)
    if write_out:
        sys.stdout.write(write_out.replace("%{http_code}", str(status)))
    if status >= 400:
        raise SystemExit(22)
    raise SystemExit(0)


if path == "/realms/master/protocol/openid-connect/token" and method == "POST":
    respond({"access_token": "fake-token"})
if path == "/realms/inari" and method == "GET":
    respond(state["realm"])
if path == "/admin/realms/inari" and method == "GET":
    respond(state["realm"])
if path == "/admin/realms/inari" and method == "PUT":
    state["realm"]["loginTheme"] = "inari"
    save()
    respond(status=204)

if path == "/admin/realms/inari/clients" and method == "GET":
    client_id = query.get("clientId", [""])[0]
    ids = {"inari-platform-admin": "admin-client-uuid", "realm-management": "realm-management-uuid"}
    respond([{"id": ids[client_id]}] if client_id in ids else [])
if path == "/admin/realms/master/clients" and method == "GET":
    if query.get("clientId", [""])[0] == "inari-keycloak-provisioner":
        respond([{"id": "provisioner-client-uuid"}])
    respond([])
if path == "/admin/realms/inari/clients/admin-client-uuid" and method == "GET":
    respond(state["client"])
if path == "/admin/realms/inari/clients/admin-client-uuid" and method == "PUT":
    state["client"] = json.loads(data)
    save()
    respond(status=204)
if path == "/admin/realms/inari/clients/admin-client-uuid/service-account-user" and method == "GET":
    respond({"id": "sa-admin"})
if path == "/admin/realms/master/clients/provisioner-client-uuid/service-account-user" and method == "GET":
    respond({"id": "sa-provisioner"})

required_prefix = "/admin/realms/inari/clients/realm-management-uuid/roles/"
if path.startswith(required_prefix) and method == "GET":
    name = path.removeprefix(required_prefix)
    respond({"id": "role-" + name, "name": name})
if path == "/admin/realms/master/roles/create-realm" and method == "GET":
    respond({"id": "create-realm-id", "name": "create-realm", "composite": False})

mapping_paths = {
    "/admin/realms/inari/users/sa-admin/role-mappings/clients/realm-management-uuid": "platformMappings",
    "/admin/realms/master/users/sa-provisioner/role-mappings/realm": "provisionerMappings",
}
if path in mapping_paths:
    key = mapping_paths[path]
    if method == "GET":
        respond(state[key])
    if method == "POST":
        # Normal fixtures already contain every required role. This deliberately
        # does not repair the missing-required negative control.
        respond(status=204)
    if method == "DELETE":
        revoked = json.loads(data)
        names = [role["name"] for role in revoked]
        state[key] = [role for role in state[key] if role["name"] not in names]
        state.setdefault("deleted", {}).setdefault(key, []).extend(names)
        save()
        respond(status=204)

# Any organization mutation, unknown client, or other API call fails closed.
record()
print("unexpected fake Keycloak call: " + method + " " + path, file=sys.stderr)
raise SystemExit(99)
