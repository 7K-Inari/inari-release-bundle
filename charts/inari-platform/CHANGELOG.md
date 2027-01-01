# Changelog

## [0.6.0-rc.5](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-v0.6.0-rc.4...inari-platform-v0.6.0-rc.5) (2027-01-01)


### Features

* enforce production deployment profiles ([#255](https://github.com/7K-Inari/inari-release-bundle/issues/255)) ([ba6c206](https://github.com/7K-Inari/inari-release-bundle/commit/ba6c206e2f39ca02f6ef71a848e253933aa9d412))
* **keycloak:** add Inari login theme ([#251](https://github.com/7K-Inari/inari-release-bundle/issues/251)) ([d469e35](https://github.com/7K-Inari/inari-release-bundle/commit/d469e350284764a7d6b013831c372d72e3398829))


### Bug Fixes

* **charts:** render valid required pod anti-affinity ([af0378d](https://github.com/7K-Inari/inari-release-bundle/commit/af0378dc7bdbb2d3f71d26d3b940e04b8457c536))
* **charts:** render valid required pod anti-affinity ([4504768](https://github.com/7K-Inari/inari-release-bundle/commit/450476830a7811553758b836595c115241f9c01f))
* **charts:** render valid required pod anti-affinity ([#261](https://github.com/7K-Inari/inari-release-bundle/issues/261)) ([af0378d](https://github.com/7K-Inari/inari-release-bundle/commit/af0378dc7bdbb2d3f71d26d3b940e04b8457c536))
* converge keycloak admin client secret ([18589ae](https://github.com/7K-Inari/inari-release-bundle/commit/18589aec60616a3eab3a3b30cd5fccb21d68958a))
* converge keycloak admin client secret ([5a0b54f](https://github.com/7K-Inari/inari-release-bundle/commit/5a0b54f8c183adc855016c1d97f4da046d5502be))
* **inari-agent:** refresh stable release v0.7.2 ([#257](https://github.com/7K-Inari/inari-release-bundle/issues/257)) ([741c5a8](https://github.com/7K-Inari/inari-release-bundle/commit/741c5a80cd79a374ce3ce15cae4a98a33a7e5632))
* **keycloak:** match anti-affinity to operator labels ([bdfed38](https://github.com/7K-Inari/inari-release-bundle/commit/bdfed38875b0675c25f9c6ab2a29fce09031a0e8))
* **keycloak:** match anti-affinity to operator labels ([59d76f6](https://github.com/7K-Inari/inari-release-bundle/commit/59d76f62c6d63d337417688bfd28e38f78b663f4))
* **keycloak:** match anti-affinity to operator labels ([#262](https://github.com/7K-Inari/inari-release-bundle/issues/262)) ([bdfed38](https://github.com/7K-Inari/inari-release-bundle/commit/bdfed38875b0675c25f9c6ab2a29fce09031a0e8))
* **keycloak:** revoke legacy client roles ([#258](https://github.com/7K-Inari/inari-release-bundle/issues/258)) ([2f67ebb](https://github.com/7K-Inari/inari-release-bundle/commit/2f67ebbc637d96d14e5590dd9c7ba5d4e8120129))

## [0.6.0-rc.4](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-v0.6.0-rc.3...inari-platform-v0.6.0-rc.4) (2026-12-16)


### Bug Fixes

* **inari-server:** refresh stable release v4.1.6 ([1ffffde](https://github.com/7K-Inari/inari-release-bundle/commit/1ffffde2a637541be0f629dee3bdb518ec1ae9fc))
* **inari-server:** refresh stable release v4.1.7 ([657b418](https://github.com/7K-Inari/inari-release-bundle/commit/657b418c6dc0f6938092062d621ac334a1f9d9eb))

## [0.6.0-rc.3](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-v0.6.0-rc.2...inari-platform-v0.6.0-rc.3) (2026-12-15)


### Bug Fixes

* **release:** record deterministic package provenance ([5168bd5](https://github.com/7K-Inari/inari-release-bundle/commit/5168bd5f711ad49db3484d8c08408e04d0b36a86))
* **release:** record deterministic package provenance ([b880413](https://github.com/7K-Inari/inari-release-bundle/commit/b880413ae7f51e89c67d81428dbb661063e93cdb))

## [0.6.0-rc.2](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-v0.6.0-rc.1...inari-platform-v0.6.0-rc.2) (2026-12-15)


### Features

* **e2e:** add CNPG backup and recovery configuration ([2847718](https://github.com/7K-Inari/inari-release-bundle/commit/2847718986c7816f4b3be8ceba7cbe9b0122891c))
* **e2e:** nightly-reset CNPG backup/recovery config and suspended reset orchestration ([beaf81d](https://github.com/7K-Inari/inari-release-bundle/commit/beaf81da83ccd0bab2db765215ef02d0cbdd57d2))


### Bug Fixes

* **inari-server:** refresh stable release v4.1.5 ([c2ee904](https://github.com/7K-Inari/inari-release-bundle/commit/c2ee904554b01cab8a4e2c1833f63f585960c4dc))

## [0.6.0-rc.1](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-v0.5.0...inari-platform-v0.6.0-rc.1) (2026-12-09)


### ⚠ BREAKING CHANGES

* **gitops:** existing hubs must delete the platform.inari.io CRs and CRDs directly (no adoption/migration — D7, pre-release); see the Phase 4 task report for the teardown runbook.
* charts/dex is deleted; install Dex via the official dexidp chart (operator-rendered Application or gitops/dev/dex.yaml).
* replace umbrella charts with gitops composition; rewrite CI for ArgoCD e2e
* the Keycloak operator no longer creates an Ingress; enable keycloak.route (or inariServer.route) with gateway.name set to an existing Gateway to expose the services.

### Features

* **chart:** install/upgrade hardening ([#28](https://github.com/7K-Inari/inari-release-bundle/issues/28)) ([3b207fd](https://github.com/7K-Inari/inari-release-bundle/commit/3b207fd17ff8dc6e4474a6debb72233fffe70089))
* **chart:** skip keycloak role/db creation when using external Keycloak ([26b5db2](https://github.com/7K-Inari/inari-release-bundle/commit/26b5db240d6ea278356ccedcb013286275c9d818))
* **chart:** support shared CNPG/Keycloak operators ([9cc3d23](https://github.com/7K-Inari/inari-release-bundle/commit/9cc3d230ccbc673c3112943178d8a69dbc5b33f6))
* expose routes via Gateway API HTTPRoutes instead of Ingress ([#35](https://github.com/7K-Inari/inari-release-bundle/issues/35)) ([5e93e22](https://github.com/7K-Inari/inari-release-bundle/commit/5e93e22441572d5e6cd1c62ba0aab46d5ae45926))
* external Keycloak + existing-secret support; new inari-console chart ([086c844](https://github.com/7K-Inari/inari-release-bundle/commit/086c8447af21d25020060da72d4f73ed6f08f6e9))
* external Keycloak + existing-secret support; new inari-console chart ([0a2f828](https://github.com/7K-Inari/inari-release-bundle/commit/0a2f828b32467b8a0fe426816e005badae8a5898))
* **gitops:** remove the inari-operator Applications from the hub (operator sunset Phase 4) ([#116](https://github.com/7K-Inari/inari-release-bundle/issues/116)) ([91d4749](https://github.com/7K-Inari/inari-release-bundle/commit/91d47495bc1e757b2ebae152341993bfc51418aa))
* HTTPRoute annotations and pathPrefix support ([#36](https://github.com/7K-Inari/inari-release-bundle/issues/36)) ([f668a0b](https://github.com/7K-Inari/inari-release-bundle/commit/f668a0b08049a66b75f086f926211c45478f004b))
* **inari-platform:** promote the argocd OIDC/RBAC baseline, reconciled to ClusterDex semantics (M5W3) ([#109](https://github.com/7K-Inari/inari-release-bundle/issues/109)) ([ef3b9c4](https://github.com/7K-Inari/inari-release-bundle/commit/ef3b9c4c5cd2cf757a259a22a12f50ae7ab5fed2))
* **keycloak:** configurable platform admin client role via keycloak.adminRole ([#33](https://github.com/7K-Inari/inari-release-bundle/issues/33)) ([8ec395a](https://github.com/7K-Inari/inari-release-bundle/commit/8ec395aa98763bc1a51c88032c47c984426c6964))
* **keycloak:** migrate realm/client management to provider-keycloak (operator sunset Phase 3) ([#115](https://github.com/7K-Inari/inari-release-bundle/issues/115)) ([baf9a12](https://github.com/7K-Inari/inari-release-bundle/commit/baf9a12288d67b1678bf7586d9e493f242868f40))
* **keycloak:** service-account admin client instead of admin user/password ([#32](https://github.com/7K-Inari/inari-release-bundle/issues/32)) ([9bc44d3](https://github.com/7K-Inari/inari-release-bundle/commit/9bc44d3ea16d09d61bd0b39295908b9cbfafe5b3))
* **keycloak:** verify admin API access in realm-verify hook job ([#34](https://github.com/7K-Inari/inari-release-bundle/issues/34)) ([3d6e9d9](https://github.com/7K-Inari/inari-release-bundle/commit/3d6e9d9b4b7e6d878db3c91d99c200e95b5b868f))
* **release:** add bundle-only RC cadence and pinned E2E ([7729766](https://github.com/7K-Inari/inari-release-bundle/commit/7729766aff7a5dfe484505d33786938dd6379d9b))
* **release:** centralize charts in inari-release-bundle + per-merge edge releases ([#54](https://github.com/7K-Inari/inari-release-bundle/issues/54)) ([65b30c1](https://github.com/7K-Inari/inari-release-bundle/commit/65b30c1cced4af9d8fcea202c9ede0f6d4ebbd75))
* replace umbrella charts with gitops composition; rewrite CI for ArgoCD e2e ([1843db0](https://github.com/7K-Inari/inari-release-bundle/commit/1843db0e390e415e61be6f6d09e4b3923017c49b))
* retire in-house dex chart in favor of the official dexidp chart ([#56](https://github.com/7K-Inari/inari-release-bundle/issues/56)) ([850d8ff](https://github.com/7K-Inari/inari-release-bundle/commit/850d8ffe4b7db81be48e9d6711fdd31adb10390e))


### Bug Fixes

* **chart:** reference bootstrap secret keys in postInit role creation ([706d136](https://github.com/7K-Inari/inari-release-bundle/commit/706d136218a50db67bc965b2cb2b61caab9c4151))
* **chart:** reference bootstrap secret keys in postInit role creation ([f269217](https://github.com/7K-Inari/inari-release-bundle/commit/f269217b31d3af1ce47ca529d960fbe1bb4ccf49))
* **charts:** double-space release-please marker comments for yamllint ([e6a1c8c](https://github.com/7K-Inari/inari-release-bundle/commit/e6a1c8cb68f6b58a0832863b988e979b7a854188))
* **inari-agent:** declare 0.7.x compatibility ([eb2a6e0](https://github.com/7K-Inari/inari-release-bundle/commit/eb2a6e0d6539c7046d19da6c2cb8c7a3023250dc))
* **inari-agent:** refresh stable release v0.7.0 ([4377b4b](https://github.com/7K-Inari/inari-release-bundle/commit/4377b4bebcac7fbf65a57f94d9fb27b7b604ff1d))
* **inari-platform:** inject KEYCLOAK_CLIENT_SECRET into inari-operator Deployment ([#30](https://github.com/7K-Inari/inari-release-bundle/issues/30)) ([30640ae](https://github.com/7K-Inari/inari-release-bundle/commit/30640ae0e5fba1790acd276b1c5d6e2c59f773bd))
* **inari-server:** refresh stable release v4.1.2 ([673ebb2](https://github.com/7K-Inari/inari-release-bundle/commit/673ebb2dfead14a562047d4ebc845473253609ee))
* **inari-server:** refresh stable release v4.1.3 ([70e95d0](https://github.com/7K-Inari/inari-release-bundle/commit/70e95d06f792af1997ddd7edd51f12647c063178))
* **inari-server:** refresh stable release v4.1.4 ([0ac136d](https://github.com/7K-Inari/inari-release-bundle/commit/0ac136d45e38537759f94e69c0f835ed6fabe4d0))
* **release:** limit RC cadence to bundle charts ([951414a](https://github.com/7K-Inari/inari-release-bundle/commit/951414a11bc0b646a606e38f224b2be7303f1441))
* **release:** open immutable bundle RC window ([680d7c8](https://github.com/7K-Inari/inari-release-bundle/commit/680d7c8857f6aaf85f1189109586682110b39a3d))
* **release:** open immutable bundle RC window ([762b47d](https://github.com/7K-Inari/inari-release-bundle/commit/762b47d1e469be014a7627632a7de6782f2b4870))

## [0.5.0](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-v0.4.0...inari-platform-v0.5.0) (2026-11-13)


### ⚠ BREAKING CHANGES

* **gitops:** existing hubs must delete the platform.inari.io CRs and CRDs directly (no adoption/migration — D7, pre-release); see the Phase 4 task report for the teardown runbook.
* charts/dex is deleted; install Dex via the official dexidp chart (operator-rendered Application or gitops/dev/dex.yaml).
* replace umbrella charts with gitops composition; rewrite CI for ArgoCD e2e
* the Keycloak operator no longer creates an Ingress; enable keycloak.route (or inariServer.route) with gateway.name set to an existing Gateway to expose the services.

### Features

* **chart:** install/upgrade hardening ([#28](https://github.com/7K-Inari/inari-release-bundle/issues/28)) ([3b207fd](https://github.com/7K-Inari/inari-release-bundle/commit/3b207fd17ff8dc6e4474a6debb72233fffe70089))
* **chart:** make console OIDC redirect URIs configurable ([03ede7b](https://github.com/7K-Inari/inari-release-bundle/commit/03ede7b510069877a44d89459513416628d8b310))
* **chart:** make console OIDC redirect URIs configurable ([44a0960](https://github.com/7K-Inari/inari-release-bundle/commit/44a096052a913640ed76917f0ccf73bc8f255458))
* **chart:** skip keycloak role/db creation when using external Keycloak ([26b5db2](https://github.com/7K-Inari/inari-release-bundle/commit/26b5db240d6ea278356ccedcb013286275c9d818))
* **chart:** support shared CNPG/Keycloak operators ([9cc3d23](https://github.com/7K-Inari/inari-release-bundle/commit/9cc3d230ccbc673c3112943178d8a69dbc5b33f6))
* expose routes via Gateway API HTTPRoutes instead of Ingress ([#35](https://github.com/7K-Inari/inari-release-bundle/issues/35)) ([5e93e22](https://github.com/7K-Inari/inari-release-bundle/commit/5e93e22441572d5e6cd1c62ba0aab46d5ae45926))
* external Keycloak + existing-secret support; new inari-console chart ([086c844](https://github.com/7K-Inari/inari-release-bundle/commit/086c8447af21d25020060da72d4f73ed6f08f6e9))
* external Keycloak + existing-secret support; new inari-console chart ([0a2f828](https://github.com/7K-Inari/inari-release-bundle/commit/0a2f828b32467b8a0fe426816e005badae8a5898))
* **gitops:** remove the inari-operator Applications from the hub (operator sunset Phase 4) ([#116](https://github.com/7K-Inari/inari-release-bundle/issues/116)) ([91d4749](https://github.com/7K-Inari/inari-release-bundle/commit/91d47495bc1e757b2ebae152341993bfc51418aa))
* HTTPRoute annotations and pathPrefix support ([#36](https://github.com/7K-Inari/inari-release-bundle/issues/36)) ([f668a0b](https://github.com/7K-Inari/inari-release-bundle/commit/f668a0b08049a66b75f086f926211c45478f004b))
* **inari-platform:** promote the argocd OIDC/RBAC baseline, reconciled to ClusterDex semantics (M5W3) ([#109](https://github.com/7K-Inari/inari-release-bundle/issues/109)) ([ef3b9c4](https://github.com/7K-Inari/inari-release-bundle/commit/ef3b9c4c5cd2cf757a259a22a12f50ae7ab5fed2))
* **keycloak:** configurable platform admin client role via keycloak.adminRole ([#33](https://github.com/7K-Inari/inari-release-bundle/issues/33)) ([8ec395a](https://github.com/7K-Inari/inari-release-bundle/commit/8ec395aa98763bc1a51c88032c47c984426c6964))
* **keycloak:** migrate realm/client management to provider-keycloak (operator sunset Phase 3) ([#115](https://github.com/7K-Inari/inari-release-bundle/issues/115)) ([baf9a12](https://github.com/7K-Inari/inari-release-bundle/commit/baf9a12288d67b1678bf7586d9e493f242868f40))
* **keycloak:** service-account admin client instead of admin user/password ([#32](https://github.com/7K-Inari/inari-release-bundle/issues/32)) ([9bc44d3](https://github.com/7K-Inari/inari-release-bundle/commit/9bc44d3ea16d09d61bd0b39295908b9cbfafe5b3))
* **keycloak:** verify admin API access in realm-verify hook job ([#34](https://github.com/7K-Inari/inari-release-bundle/issues/34)) ([3d6e9d9](https://github.com/7K-Inari/inari-release-bundle/commit/3d6e9d9b4b7e6d878db3c91d99c200e95b5b868f))
* **release:** centralize charts in inari-release-bundle + per-merge edge releases ([#54](https://github.com/7K-Inari/inari-release-bundle/issues/54)) ([65b30c1](https://github.com/7K-Inari/inari-release-bundle/commit/65b30c1cced4af9d8fcea202c9ede0f6d4ebbd75))
* replace umbrella charts with gitops composition; rewrite CI for ArgoCD e2e ([1843db0](https://github.com/7K-Inari/inari-release-bundle/commit/1843db0e390e415e61be6f6d09e4b3923017c49b))
* retire in-house dex chart in favor of the official dexidp chart ([#56](https://github.com/7K-Inari/inari-release-bundle/issues/56)) ([850d8ff](https://github.com/7K-Inari/inari-release-bundle/commit/850d8ffe4b7db81be48e9d6711fdd31adb10390e))


### Bug Fixes

* **chart:** reference bootstrap secret keys in postInit role creation ([706d136](https://github.com/7K-Inari/inari-release-bundle/commit/706d136218a50db67bc965b2cb2b61caab9c4151))
* **chart:** reference bootstrap secret keys in postInit role creation ([f269217](https://github.com/7K-Inari/inari-release-bundle/commit/f269217b31d3af1ce47ca529d960fbe1bb4ccf49))
* **inari-platform:** inject KEYCLOAK_CLIENT_SECRET into inari-operator Deployment ([#30](https://github.com/7K-Inari/inari-release-bundle/issues/30)) ([30640ae](https://github.com/7K-Inari/inari-release-bundle/commit/30640ae0e5fba1790acd276b1c5d6e2c59f773bd))

## [0.4.0](https://github.com/7K-Inari/inari-helm-charts/compare/platform-config-v0.3.0...platform-config-v0.4.0) (2026-09-18)


### Features

* **platform-config:** seed platform-admins group with dev-admin member ([#44](https://github.com/7K-Inari/inari-helm-charts/issues/44)) ([e36f4d9](https://github.com/7K-Inari/inari-helm-charts/commit/e36f4d9bab747dd5f79b1fc30b7e35e18fa23694))


### Bug Fixes

* **ci:** bump chart-testing-action to v2.8.0 (stale cosign v2.4.1 pin) ([#48](https://github.com/7K-Inari/inari-helm-charts/issues/48)) ([a937a43](https://github.com/7K-Inari/inari-helm-charts/commit/a937a43db98a8404464ac778262f4cfae8654f5c))

## [0.3.0](https://github.com/7K-Inari/inari-helm-charts/compare/platform-config-v0.2.2...platform-config-v0.3.0) (2026-09-12)


### Features

* **keycloak:** add inari-cli public client (device authorization grant) ([#46](https://github.com/7K-Inari/inari-helm-charts/issues/46)) ([1ebfd66](https://github.com/7K-Inari/inari-helm-charts/commit/1ebfd663c0c4efcb96377aaeead7703bd3e4479c))

## [0.2.2](https://github.com/7K-Inari/inari-helm-charts/compare/platform-config-v0.2.1...platform-config-v0.2.2) (2026-08-30)


### Bug Fixes

* **ci:** consume charts from per-repo GHCR paths and make packages public ([#42](https://github.com/7K-Inari/inari-helm-charts/issues/42)) ([b92543c](https://github.com/7K-Inari/inari-helm-charts/commit/b92543cf552a88869dbdb3de7ea17506c14397ed))

## [0.2.1](https://github.com/7K-Inari/inari-helm-charts/compare/platform-config-v0.2.0...platform-config-v0.2.1) (2026-08-28)


### Bug Fixes

* **release:** align platform-config Chart.yaml to v0.2.0 and use helm release-type ([4426bf6](https://github.com/7K-Inari/inari-helm-charts/commit/4426bf69e5a6b1f7f0bcac6984b951741cf4a07c))

## [0.2.0](https://github.com/7K-Inari/inari-helm-charts/compare/platform-config-v0.1.0...platform-config-v0.2.0) (2026-08-28)


### Features

* add platform-config chart (CNPG cluster + keycloak realm glue) with ArgoCD hooks ([0dc84ca](https://github.com/7K-Inari/inari-helm-charts/commit/0dc84ca63a12199f18fcbd627652cf7db39cd6e6))


### Bug Fixes

* **ci:** yamllint comment spacing in platform-config Chart.yaml ([bddf1cb](https://github.com/7K-Inari/inari-helm-charts/commit/bddf1cbc30135680d3fd510652bc4fa56776f6d4))
* **platform-config:** move client roles to top-level roles.client map ([8315a05](https://github.com/7K-Inari/inari-helm-charts/commit/8315a05a4f270ecb77622a4153ff9c82c6a41ea2))
