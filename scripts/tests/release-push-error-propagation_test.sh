#!/usr/bin/env bash
# Dynamic contract for release.yaml's Helm push output and status propagation.
set -euo pipefail
cd "$(dirname "$0")/../.."

fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture/bin"
awk '/- name: Push chart as OCI artifact/{found=1} found && /^        run: \|$/{run=1;next} run && /^      - name: Verify published chart/{exit} run {sub(/^          /, ""); print}' .github/workflows/release.yaml > "$fixture/push.sh"

cat > "$fixture/bin/helm" <<'SH'
#!/usr/bin/env bash
set -u
if [ "${FAKE_HELM_MODE:-success}" = failure ]; then
  echo 'simulated registry error: graphs quota exceeded' >&2
  exit 17
fi
printf 'Pushed: ghcr.io/7k-inari/charts/inari-platform-graphs:0.3.0-rc.4\n'
printf 'Digest: sha256:5c92ddae48107b802573996f35ec6b3f107b095a2bf030b093e8554edd887e66\n'
SH
chmod 700 "$fixture/bin/helm"

run_push() {
  local mode=$1
  set +e
  PATH="$fixture/bin:$PATH" FAKE_HELM_MODE="$mode" PACKAGE_PATH=dist/inari-platform-graphs-0.3.0-rc.4.tgz \
    GITHUB_OUTPUT="$fixture/$mode.github-output" bash "$fixture/push.sh" \
    > "$fixture/$mode.stdout" 2> "$fixture/$mode.stderr"
  local rc=$?
  set -e
  printf '%s\n' "$rc" > "$fixture/$mode.rc"
}

run_push failure
[ "$(cat "$fixture/failure.rc")" -eq 17 ] || {
  echo "FAIL: expected exact exit status 17, got $(cat "$fixture/failure.rc")" >&2
  exit 1
}
[ "$(wc -l < "$fixture/failure.stderr")" -eq 1 ] || {
  echo 'FAIL: expected one bounded fake registry error line on stderr' >&2
  exit 1
}
grep -Fq 'simulated registry error: graphs quota exceeded' "$fixture/failure.stderr" || {
  echo 'FAIL: fake registry error text was not preserved on stderr' >&2
  exit 1
}

run_push success
[ "$(cat "$fixture/success.rc")" -eq 0 ] || {
  echo "FAIL: expected successful push, got $(cat "$fixture/success.rc")" >&2
  exit 1
}
grep -Fq 'Pushed: ghcr.io/7k-inari/charts/inari-platform-graphs:0.3.0-rc.4' "$fixture/success.stdout" || {
  echo 'FAIL: success output missing pushed chart reference' >&2
  exit 1
}
grep -Fq 'Digest: sha256:5c92ddae48107b802573996f35ec6b3f107b095a2bf030b093e8554edd887e66' "$fixture/success.stdout" || {
  echo 'FAIL: success output missing digest' >&2
  exit 1
}
grep -Fq 'digest=sha256:5c92ddae48107b802573996f35ec6b3f107b095a2bf030b093e8554edd887e66' "$fixture/success.github-output" || {
  echo 'FAIL: GITHUB_OUTPUT digest missing or incorrect' >&2
  exit 1
}

echo 'release Helm push error propagation tests passed'
