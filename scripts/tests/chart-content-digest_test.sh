#!/usr/bin/env bash
# Normalized chart packages are promotion evidence: timestamps, generated
# changelogs, and RC suffixes must not affect them; functional content must.
set -uo pipefail

repo_root="$(cd "$(dirname "$0")/../.." && pwd)"
sandbox="$(mktemp -d)"
trap 'rm -rf "$sandbox"' EXIT
pass=0
fail=0
check() {
  if [ "$2" = "$3" ]; then
    pass=$((pass + 1))
  else
    fail=$((fail + 1))
    echo "FAIL: $1 — expected [$2], got [$3]" >&2
  fi
}

git init -q "$sandbox"
git -C "$sandbox" config user.name test
git -C "$sandbox" config user.email test@example.invalid
mkdir -p "$sandbox/charts/inari-console/templates"
cat > "$sandbox/charts/inari-console/Chart.yaml" <<'EOF'
apiVersion: v2
name: inari-console
version: 1.0.0-rc.1 # x-release-please-version
appVersion: 2.0.0
annotations:
  inari.io/release-channel: "rc"
  inari.io/candidate-lock-hash: "sha256:abc"
EOF
cat > "$sandbox/charts/inari-console/values.yaml" <<'EOF'
bundle:
  tag: 2.0.0
EOF
cat > "$sandbox/charts/inari-console/templates/configmap.yaml" <<'EOF'
apiVersion: v1
kind: ConfigMap
metadata:
  name: contract
EOF
echo 'release candidate changelog' > "$sandbox/charts/inari-console/CHANGELOG.md"
git -C "$sandbox" add charts/inari-console
GIT_AUTHOR_DATE=2000-01-01T00:00:00Z GIT_COMMITTER_DATE=2000-01-01T00:00:00Z git -C "$sandbox" commit -q -m 'fix: rc candidate'
rc_ref=$(git -C "$sandbox" rev-parse HEAD)

digest() {
  scripts/rc-candidate.sh digest --bundle-root "$sandbox" --bundle-ref "$1" --chart-path charts/inari-console
}
cd "$repo_root" || exit 1
first=$(digest "$rc_ref")
second=$(digest "$rc_ref")
check "same immutable chart content has a reproducible digest" "$first" "$second"

sed -i 's/version: 1.0.0-rc.1/version: 1.0.0/' "$sandbox/charts/inari-console/Chart.yaml"
sed -i 's/release-channel: "rc"/release-channel: "stable"/' "$sandbox/charts/inari-console/Chart.yaml"
echo 'different generated stable changelog' > "$sandbox/charts/inari-console/CHANGELOG.md"
git -C "$sandbox" add charts/inari-console
GIT_AUTHOR_DATE=2020-01-01T00:00:00Z GIT_COMMITTER_DATE=2020-01-01T00:00:00Z git -C "$sandbox" commit -q -m 'fix: stable promotion'
stable_ref=$(git -C "$sandbox" rev-parse HEAD)
stable=$(digest "$stable_ref")
check "RC suffix/channel/changelog normalization preserves functional identity" "$first" "$stable"

echo 'replicaCount: 2' >> "$sandbox/charts/inari-console/values.yaml"
git -C "$sandbox" add charts/inari-console/values.yaml
GIT_AUTHOR_DATE=2021-01-01T00:00:00Z GIT_COMMITTER_DATE=2021-01-01T00:00:00Z git -C "$sandbox" commit -q -m 'fix: functional change'
changed_ref=$(git -C "$sandbox" rev-parse HEAD)
changed=$(digest "$changed_ref")
if [ "$changed" != "$stable" ]; then
  pass=$((pass + 1))
else
  fail=$((fail + 1))
  echo "FAIL: functional values change did not change content digest" >&2
fi

echo "pass=$pass fail=$fail"
[ "$fail" -eq 0 ]
