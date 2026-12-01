#!/usr/bin/env bash
# Fixture against the exact action-v5.0.0 release-please library and schema.
set -euo pipefail
cd "$(dirname "$0")/../.."

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
npm install --prefix "$work" --no-save --no-audit --no-fund \
  release-please@17.6.0 ajv@8.17.1 >/dev/null

if [ "$#" -eq 0 ]; then
  set -- release-please-config.json
fi
node scripts/tests/release-please-prerelease.fixture.mjs "$work" "$@"
