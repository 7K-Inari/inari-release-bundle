#!/usr/bin/env bash
# Resolve one immutable, reviewed stable-component set for every bundle E2E caller.
# Only bundle charts have an RC channel; component releases remain stable.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
exec node "$SCRIPT_DIR/rc-candidate.mjs" "$@"
