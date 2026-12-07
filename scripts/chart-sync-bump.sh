#!/usr/bin/env bash
# chart-sync-bump.sh — bump charts/<chart>/Chart.yaml appVersion (and, for
# inari-console, values.yaml bundle.tag) to <version>. For inari-agent, update
# charts/inari-platform/values.yaml agent.recommended. Idempotent: a no-op when
# the selected stable pin already equals <version>.
#
# Usage: scripts/chart-sync-bump.sh <chart> <version>   (run from repo root)
#   <chart>    inari-server, inari-console, or inari-agent
#   <version>  stable X.Y.Z (a leading "v" is stripped). Components never emit RCs.
#
# Prints "changed=true|false"; also appends changed=... to $GITHUB_OUTPUT
# when that variable is set (GitHub Actions).
set -euo pipefail

chart="${1:?usage: chart-sync-bump.sh <chart> <version>}"
version="${2:?usage: chart-sync-bump.sh <chart> <version>}"
version="${version#v}"

report() {
  echo "changed=$1"
  [ -n "${GITHUB_OUTPUT:-}" ] && echo "changed=$1" >> "$GITHUB_OUTPUT"
}

case "$chart" in
  inari-server|inari-console|inari-agent) ;;
  *) echo "chart-sync-bump: unknown chart '$chart' (expected inari-server, inari-console, or inari-agent)" >&2; exit 1 ;;
esac
echo "$version" | grep -qE '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' \
  || { echo "chart-sync-bump: bad version '$version' (expected stable X.Y.Z; components never emit RCs)" >&2; exit 1; }

if [ "$chart" = "inari-agent" ]; then
  values_yaml="charts/inari-platform/values.yaml"
  [ -f "$values_yaml" ] || { echo "chart-sync-bump: no values.yaml at charts/inari-platform" >&2; exit 1; }
  current="$(sed -n '/^agent:/,/^[a-z]/p' "$values_yaml" | grep -E '^  recommended:' | awk '{print $2}' | tr -d '"')"
  if [ "$current" = "$version" ]; then
    echo "agent recommendation already $version — no-op"
    report false
    exit 0
  fi
  sed -i "/^agent:/,/^[a-z]/ s/^  recommended:.*/  recommended: \"$version\"/" "$values_yaml"
  report true
  exit 0
fi

chart_yaml="charts/$chart/Chart.yaml"
[ -f "$chart_yaml" ] || { echo "chart-sync-bump: no Chart.yaml at charts/$chart" >&2; exit 1; }

current="$(grep -E '^appVersion:' "$chart_yaml" | awk '{print $2}' | tr -d '"')"
if [ "$current" = "$version" ]; then
  echo "appVersion already $version — no-op"
  report false
  exit 0
fi

sed -i "s/^appVersion:.*/appVersion: $version/" "$chart_yaml"
if [ "$chart" = "inari-console" ]; then
  # Keep the bundle tag pinned to the same UI release.
  sed -i "/^bundle:/,/^[a-z]/ s/^  tag:.*/  tag: $version/" charts/inari-console/values.yaml
fi
report true
