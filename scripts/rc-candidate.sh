#!/usr/bin/env bash
# Resolve one immutable, reviewed component set for every bundle E2E caller.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
exec node "$SCRIPT_DIR/rc-candidate.mjs" "$@"
