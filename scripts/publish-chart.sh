#!/usr/bin/env bash
# Package and publish one Helm chart without ever replacing an existing OCI version.
set -euo pipefail

CHART_PATH=""
VERSION=""
DRY_RUN=false
REGISTRY="oci://ghcr.io/7k-inari/charts"

fail() {
  printf 'publish-chart: %s\n' "$*" >&2
  exit 1
}

usage() {
  printf 'usage: %s --chart-path PATH --version X.Y.Z[-suffix] [--dry-run]\n' "$0"
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --chart-path)
      [ "$#" -ge 2 ] || fail "--chart-path requires a value"
      CHART_PATH=$2
      shift 2
      ;;
    --version)
      [ "$#" -ge 2 ] || fail "--version requires a value"
      VERSION=$2
      shift 2
      ;;
    --dry-run)
      DRY_RUN=true
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      fail "unknown argument: $1"
      ;;
  esac
done

[ -n "$CHART_PATH" ] && [ -n "$VERSION" ] || fail "$(usage)"
[[ "$VERSION" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$ ]] \
  || fail "version must be stable or prerelease SemVer without a leading v"
[ -f "$CHART_PATH/Chart.yaml" ] || fail "no Chart.yaml at $CHART_PATH"
command -v helm >/dev/null 2>&1 || fail "helm is required"
command -v oras >/dev/null 2>&1 || fail "oras is required"
command -v sha256sum >/dev/null 2>&1 || fail "sha256sum is required"
command -v tar >/dev/null 2>&1 || fail "tar is required"
command -v gzip >/dev/null 2>&1 || fail "gzip is required"

CHART_NAME=$(awk '/^name:/ {print $2; exit}' "$CHART_PATH/Chart.yaml")
[[ "$CHART_NAME" =~ ^[a-z0-9][a-z0-9-]*$ ]] || fail "invalid chart name '$CHART_NAME'"
CHART_REPOSITORY="ghcr.io/7k-inari/charts/$CHART_NAME"

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

# Helm preserves source mtimes and gzip metadata. Normalize only non-semantic
# archive metadata so identical chart content is stable across fresh checkouts.
canonicalize_package() {
  local input=$1 output=$2 unpack=$3
  if tar -tzf "$input" | grep -Eq '(^/|(^|/)\.\.(/|$))'; then
    fail "unsafe path in chart package $input"
  fi
  rm -rf "$unpack"
  mkdir -p "$unpack"
  tar --no-same-owner --no-same-permissions --keep-directory-symlink \
    -xzf "$input" -C "$unpack"
  (
    cd "$unpack"
    tar --sort=name --owner=0 --group=0 --numeric-owner --mtime='@0' -cf - "$CHART_NAME" | gzip -n > "$output"
  )
}

if grep -q '^dependencies:' "$CHART_PATH/Chart.yaml"; then
  helm dependency build "$CHART_PATH"
fi
mkdir -p "$WORK/raw"
helm package "$CHART_PATH" --version "$VERSION" --destination "$WORK/raw"
RAW_PACKAGE_PATH="$WORK/raw/$CHART_NAME-$VERSION.tgz"
[ -f "$RAW_PACKAGE_PATH" ] || fail "Helm did not create $RAW_PACKAGE_PATH"
PACKAGE_PATH="$WORK/$CHART_NAME-$VERSION.tgz"
canonicalize_package "$RAW_PACKAGE_PATH" "$PACKAGE_PATH" "$WORK/unpack-local"
PACKAGE_DIGEST="sha256:$(sha256sum "$PACKAGE_PATH" | awk '{print $1}')"
ACTIVE_PACKAGE_PATH="$PACKAGE_PATH"

PULL_OUTPUT=""
PULL_STATUS=0
PULL_DIR=""
pull_chart() {
  PULL_DIR="$WORK/pull"
  rm -rf "$PULL_DIR"
  mkdir -p "$PULL_DIR"
  set +e
  PULL_OUTPUT=$(helm pull "$REGISTRY/$CHART_NAME" --version "$VERSION" --destination "$PULL_DIR" 2>&1)
  PULL_STATUS=$?
  set -e
}

is_not_found() {
  # Accept only explicit registry/Helm absence messages. A bare HTTP 404 or a
  # network error such as "no such host" says nothing about whether the version exists.
  grep -Eiq '(:[[:space:]]*not found[[:space:]]*$|chart not found[[:space:]]*$|manifest unknown[[:space:]]*$)' <<<"$1"
}

ALREADY_PUBLISHED=false
PUBLISHED=false
pull_chart
if [ "$PULL_STATUS" -eq 0 ]; then
  EXISTING_PACKAGE="$PULL_DIR/$CHART_NAME-$VERSION.tgz"
  [ -f "$EXISTING_PACKAGE" ] || fail "existing chart pull did not create $EXISTING_PACKAGE"
  EXISTING_CANONICAL="$WORK/$CHART_NAME-$VERSION-existing.tgz"
  canonicalize_package "$EXISTING_PACKAGE" "$EXISTING_CANONICAL" "$WORK/unpack-existing"
  if ! cmp -s "$PACKAGE_PATH" "$EXISTING_CANONICAL"; then
    fail "collision: $CHART_NAME:$VERSION already exists with different chart content"
  fi
  # Preserve the already-published artifact bytes and their actual package digest.
  ACTIVE_PACKAGE_PATH="$EXISTING_PACKAGE"
  PACKAGE_DIGEST="sha256:$(sha256sum "$EXISTING_PACKAGE" | awk '{print $1}')"
  ALREADY_PUBLISHED=true
elif ! is_not_found "$PULL_OUTPUT"; then
  printf '%s\n' "$PULL_OUTPUT" >&2
  exit "$PULL_STATUS"
fi

if [ "$ALREADY_PUBLISHED" = false ] && [ "$DRY_RUN" = false ]; then
  set +e
  PUSH_OUTPUT=$(helm push "$ACTIVE_PACKAGE_PATH" "$REGISTRY" 2>&1)
  PUSH_STATUS=$?
  set -e
  if [ "$PUSH_STATUS" -ne 0 ]; then
    printf '%s\n' "$PUSH_OUTPUT" >&2
    exit "$PUSH_STATUS"
  fi
  PUBLISHED=true
fi

# Verify the exact bytes in the registry after an actual publish. Registry
# propagation may be briefly delayed, so only this read gets bounded retries.
if [ "$DRY_RUN" = false ]; then
  verified=false
  for attempt in 1 2 3; do
    pull_chart
    if [ "$PULL_STATUS" -eq 0 ]; then
      VERIFIED_PACKAGE="$PULL_DIR/$CHART_NAME-$VERSION.tgz"
      [ -f "$VERIFIED_PACKAGE" ] || fail "verification pull did not create $VERIFIED_PACKAGE"
      cmp -s "$ACTIVE_PACKAGE_PATH" "$VERIFIED_PACKAGE" \
        || fail "published package bytes differ from the selected local or existing package"
      verified=true
      break
    fi
    if ! is_not_found "$PULL_OUTPUT"; then
      printf '%s\n' "$PULL_OUTPUT" >&2
      exit "$PULL_STATUS"
    fi
    if [ "$attempt" -lt 3 ]; then
      sleep "${PUBLISH_VERIFY_DELAY:-2}"
    fi
  done
  [ "$verified" = true ] || fail "chart did not become visible after publication"
fi

OCI_DIGEST=""
if [ "$ALREADY_PUBLISHED" = true ] || [ "$PUBLISHED" = true ]; then
  OCI_DIGEST=$(oras resolve "$CHART_REPOSITORY:$VERSION")
  [[ "$OCI_DIGEST" =~ ^sha256:[a-f0-9]{64}$ ]] || fail "ORAS returned an invalid OCI digest"
fi

printf 'name=%s\n' "$CHART_NAME"
printf 'version=%s\n' "$VERSION"
printf 'packageDigest=%s\n' "$PACKAGE_DIGEST"
printf 'digest=%s\n' "$OCI_DIGEST"
printf 'dry-run=%s\n' "$DRY_RUN"
printf 'already-published=%s\n' "$ALREADY_PUBLISHED"
printf 'published=%s\n' "$PUBLISHED"
