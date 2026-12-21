# Inari Keycloak login theme

The `inari-platform` chart packages an `inari` login theme for the Keycloak
instance it deploys. The theme covers Keycloak's client-facing authentication
pages while inheriting Keycloak 26.8.1's `keycloak.v2` templates, forms,
messages, scripts, organization selection, identity-provider flows, OTP,
WebAuthn/passkeys, recovery, device authorization, and error handling.

Only presentation changes. The chart does not modify authentication flows,
clients, scopes, mappers, users, organizations, tokens, or authorization. The
account console, admin console, email templates, and per-tenant realms are not
themed.

## How it is packaged

Theme sources live under
`charts/inari-platform/files/theme/inari/login/`. Helm renders them into the
`<release>-inari-platform-login-theme` ConfigMap at ArgoCD sync wave 0. The
Keycloak CR at wave 1 mounts that ConfigMap read-only at
`/opt/keycloak/themes/inari`.

The realm import sets `loginTheme=inari` when creating a bundled realm. Because
realm import is create-only, the existing idempotent `client-setup` PostSync job
also updates **only** `loginTheme` through the Admin REST API and reads it back.
This converges existing installations without enabling the broader realm sync.
The `realm-verify` PostSync job checks the selected theme after its existing
Admin API authentication check.

The ConfigMap uses flat keys and the volume's `items` mapping restores the
required `login/resources/...` directory layout. Fonts use `binaryData`; text
properties, CSS, and SVG use `data`. The complete payload must remain below the
Kubernetes ConfigMap 1 MiB limit.

### Operator extension and rollouts

The mount uses the Keycloak operator's `spec.unsupported.podTemplate`. Upstream
marks this extension tech preview and does not guarantee merge compatibility.
Keep all use of that field confined to
`templates/keycloak/keycloak.yaml`. Revalidate the generated StatefulSet and
login flow whenever upgrading the Keycloak operator or server.

A pod-template annotation, `inari.io/login-theme-revision`, carries the chart
version. A new chart release therefore changes the generated pod template and
forces a rollout; changing ConfigMap data alone would not reliably restart
Keycloak or invalidate its production theme caches.

## Configuration

```yaml
keycloak:
  enabled: true
  theme:
    enabled: true
```

- `keycloak.theme.enabled=true` (default): package, mount, and select `inari`.
- `keycloak.theme.enabled=false`: remove the ConfigMap and mount, and set the
  bundled realm back to `keycloak.v2`. This works for new and existing realms.
- `keycloak.enabled=false`: external Keycloak remains read-only. The chart does
  not render the theme ConfigMap or pod customization and does not set or update
  `loginTheme` on the external realm.

The current production Inari deployment uses an external, shared Keycloak and
is intentionally outside this feature's scope. Applying the theme to that
instance requires a separately reviewed `7k-app-of-apps` change limited to the
shared instance's `inari` realm.

## Local verification

Push the branch being tested, then let ArgoCD read that branch instead of the
default branch:

```sh
GITOPS_TARGET_REVISION=<feature-branch> make dev-up
```

The bootstrap smoke checks the mount and retrieves the real OIDC login page and
its Inari stylesheet. For visual verification, port-forward Keycloak and start
an OIDC login through the console client:

```sh
kubectl -n inari port-forward svc/keycloak-service 8080:8080
```

Use `keycloak.local:8080` with the existing hosts entry and the `inari-ui`
client's registered localhost redirect URI. Verify at least desktop 1440px and
mobile 390px, keyboard focus, invalid-login errors, username/password steps, and
return to the console. The `inari-tests` repository owns the reusable chart and
Playwright/axe coverage.

To test an upgrade, run bootstrap once, change the branch/revision, and run it
again against the same kind cluster. Confirm that only `loginTheme` changes in a
realm snapshot, and that re-running the same sync is a no-op. Test both the
`false` rollback and re-enabling the theme. Run `make dev-down` when finished.

## Updating design-system assets

The theme deliberately vendors only tokens, project mapping, the Inari icon,
and Geist/Geist Mono fonts. It does not bundle React or the complete design
system.

`files/theme/inari/NOTICE.md` records the exact npm package version, integrity,
source mapping, and license. To refresh the assets:

1. Download the intended `7k-design-system` npm tarball and verify its integrity.
2. Replace every vendored file from that same package version.
3. Update `NOTICE.md`, retain `DESIGN-SYSTEM-LICENSE`, and review
   `inari.css` for renamed tokens.
4. Run chart/package checks and desktop/mobile, accessibility, fresh-install,
   upgrade, rollback, and external-instance verification.
5. Do not update `login/theme.properties`'s parent without checking the pinned
   Keycloak server's actual theme resources and login flow.

## Troubleshooting

- **Theme is not listed or login falls back:** inspect the ConfigMap and the
  Keycloak pod's `/opt/keycloak/themes/inari/login/theme.properties`; then check
  the `client-setup` and `realm-verify` PostSync job logs.
- **Assets changed but the old style remains:** confirm the pod-template revision
  changed and the Keycloak rollout completed. Do not disable production theme
  caching as a workaround.
- **ConfigMap is rejected:** measure the rendered payload, including base64
  expansion. Reduce vendored assets rather than splitting the theme across
  unrelated resources.
- **Operator upgrade breaks the pod:** inspect the generated StatefulSet's
  volume and container mount. If the tech-preview merge contract is no longer
  acceptable, use a custom optimized Keycloak image instead of extending the
  pod template further.

## Release behavior

The theme is chart content, not a separate component. Existing edge, RC, and
stable workflows publish it as part of `oci://ghcr.io/7k-inari/charts/inari-platform`.
There is no custom Keycloak image to build, sign, promote, or deploy. The normal
reviewed Release PR and release smoke gates still apply.
