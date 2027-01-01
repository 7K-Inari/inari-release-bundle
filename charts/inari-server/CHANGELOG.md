# Changelog

## [0.3.0-rc.5](https://github.com/7K-Inari/inari-release-bundle/compare/inari-server-v0.3.0-rc.4...inari-server-v0.3.0-rc.5) (2027-01-01)


### Features

* **chart:** add kubeproxy metrics integrations ([dc9b210](https://github.com/7K-Inari/inari-release-bundle/commit/dc9b2108846e4ce61726652b16bd791244d74d62))
* **chart:** add kubeproxy private metrics integrations ([2a92160](https://github.com/7K-Inari/inari-release-bundle/commit/2a921602a47f885fea712e9ac6045fe2ae8a9725))
* **chart:** add optional W3 service metric rules ([84a77ec](https://github.com/7K-Inari/inari-release-bundle/commit/84a77ecd964dd06d796c2022ee531a64467549d2))
* **chart:** add private server metrics integrations ([d7e7ad5](https://github.com/7K-Inari/inari-release-bundle/commit/d7e7ad5ee3102ad6b7f5f0a97e2b8e251a398c7e))
* **chart:** expose private server metrics integrations ([10f00a9](https://github.com/7K-Inari/inari-release-bundle/commit/10f00a910b1bcf425d69ca3798c4e2026c73e39f))
* enforce production deployment profiles ([#255](https://github.com/7K-Inari/inari-release-bundle/issues/255)) ([ba6c206](https://github.com/7K-Inari/inari-release-bundle/commit/ba6c206e2f39ca02f6ef71a848e253933aa9d412))


### Bug Fixes

* **charts:** avoid two-node rollout surge deadlocks ([9637f5f](https://github.com/7K-Inari/inari-release-bundle/commit/9637f5fc66b55adcebd2573f695cbff2e672ac50))
* **charts:** avoid two-node rollout surge deadlocks ([4778915](https://github.com/7K-Inari/inari-release-bundle/commit/47789151b47af6cb00da96604bb308b749b571e8))
* **charts:** avoid two-node rollout surge deadlocks ([#263](https://github.com/7K-Inari/inari-release-bundle/issues/263)) ([9637f5f](https://github.com/7K-Inari/inari-release-bundle/commit/9637f5fc66b55adcebd2573f695cbff2e672ac50))
* **charts:** render valid required pod anti-affinity ([af0378d](https://github.com/7K-Inari/inari-release-bundle/commit/af0378dc7bdbb2d3f71d26d3b940e04b8457c536))
* **charts:** render valid required pod anti-affinity ([4504768](https://github.com/7K-Inari/inari-release-bundle/commit/450476830a7811553758b836595c115241f9c01f))
* **charts:** render valid required pod anti-affinity ([#261](https://github.com/7K-Inari/inari-release-bundle/issues/261)) ([af0378d](https://github.com/7K-Inari/inari-release-bundle/commit/af0378dc7bdbb2d3f71d26d3b940e04b8457c536))
* **inari-server:** refresh stable release v4.2.0 ([786a243](https://github.com/7K-Inari/inari-release-bundle/commit/786a24354c19ebba554e41b2b5b09331dda1d494))
* **inari-server:** refresh stable release v4.3.0 ([075218d](https://github.com/7K-Inari/inari-release-bundle/commit/075218dd10997ba0cf3c812334c7d4cdd5751add))
* **inari-server:** refresh stable release v4.4.0 ([19c8b15](https://github.com/7K-Inari/inari-release-bundle/commit/19c8b157b01842c2f9c4f18c90d2439dc4047ef1))

## [0.3.0-rc.4](https://github.com/7K-Inari/inari-release-bundle/compare/inari-server-v0.3.0-rc.3...inari-server-v0.3.0-rc.4) (2026-12-16)


### Bug Fixes

* **inari-server:** refresh stable release v4.1.6 ([1ffffde](https://github.com/7K-Inari/inari-release-bundle/commit/1ffffde2a637541be0f629dee3bdb518ec1ae9fc))
* **inari-server:** refresh stable release v4.1.7 ([657b418](https://github.com/7K-Inari/inari-release-bundle/commit/657b418c6dc0f6938092062d621ac334a1f9d9eb))

## [0.3.0-rc.3](https://github.com/7K-Inari/inari-release-bundle/compare/inari-server-v0.3.0-rc.2...inari-server-v0.3.0-rc.3) (2026-12-15)


### Bug Fixes

* **release:** record deterministic package provenance ([5168bd5](https://github.com/7K-Inari/inari-release-bundle/commit/5168bd5f711ad49db3484d8c08408e04d0b36a86))
* **release:** record deterministic package provenance ([b880413](https://github.com/7K-Inari/inari-release-bundle/commit/b880413ae7f51e89c67d81428dbb661063e93cdb))

## [0.3.0-rc.2](https://github.com/7K-Inari/inari-release-bundle/compare/inari-server-v0.3.0-rc.1...inari-server-v0.3.0-rc.2) (2026-12-15)


### Bug Fixes

* **inari-server:** refresh stable release v4.1.5 ([c2ee904](https://github.com/7K-Inari/inari-release-bundle/commit/c2ee904554b01cab8a4e2c1833f63f585960c4dc))

## [0.3.0-rc.1](https://github.com/7K-Inari/inari-release-bundle/compare/inari-server-v0.2.0...inari-server-v0.3.0-rc.1) (2026-12-09)


### Features

* **release:** add bundle-only RC cadence and pinned E2E ([7729766](https://github.com/7K-Inari/inari-release-bundle/commit/7729766aff7a5dfe484505d33786938dd6379d9b))


### Bug Fixes

* **charts:** double-space release-please marker comments for yamllint ([e6a1c8c](https://github.com/7K-Inari/inari-release-bundle/commit/e6a1c8cb68f6b58a0832863b988e979b7a854188))
* **inari-server:** bump appVersion to v4.0.0 ([46a5981](https://github.com/7K-Inari/inari-release-bundle/commit/46a59810f007abf1ad8b6dde2d83b8ca28b6454e))
* **inari-server:** bump appVersion to v4.1.0 ([d66e989](https://github.com/7K-Inari/inari-release-bundle/commit/d66e9890c7ab42467d3c5536db28f67be26e6be9))
* **inari-server:** bump appVersion to v4.1.1 ([9a6624c](https://github.com/7K-Inari/inari-release-bundle/commit/9a6624c53727d265c4d388e97aea068cc1c928bd))
* **inari-server:** refresh stable release v4.1.2 ([673ebb2](https://github.com/7K-Inari/inari-release-bundle/commit/673ebb2dfead14a562047d4ebc845473253609ee))
* **inari-server:** refresh stable release v4.1.3 ([70e95d0](https://github.com/7K-Inari/inari-release-bundle/commit/70e95d06f792af1997ddd7edd51f12647c063178))
* **inari-server:** refresh stable release v4.1.4 ([0ac136d](https://github.com/7K-Inari/inari-release-bundle/commit/0ac136d45e38537759f94e69c0f835ed6fabe4d0))
* **release:** limit RC cadence to bundle charts ([951414a](https://github.com/7K-Inari/inari-release-bundle/commit/951414a11bc0b646a606e38f224b2be7303f1441))
* **release:** open immutable bundle RC window ([680d7c8](https://github.com/7K-Inari/inari-release-bundle/commit/680d7c8857f6aaf85f1189109586682110b39a3d))
* **release:** open immutable bundle RC window ([762b47d](https://github.com/7K-Inari/inari-release-bundle/commit/762b47d1e469be014a7627632a7de6782f2b4870))

## [0.2.0](https://github.com/7K-Inari/inari-release-bundle/compare/inari-server-v0.1.9...inari-server-v0.2.0) (2026-11-13)


### Features

* **flipt:** optional Flipt subchart wired as the OFREP flag provider ([#92](https://github.com/7K-Inari/inari-release-bundle/issues/92)) ([f50221c](https://github.com/7K-Inari/inari-release-bundle/commit/f50221cd727153853a95b064990298a3e9615c82))
* **inari-server:** wire agent compat ConfigMap into server env ([#55](https://github.com/7K-Inari/inari-release-bundle/issues/55)) ([351bee2](https://github.com/7K-Inari/inari-release-bundle/commit/351bee28baccf6a2e06277eb02bb51db7951dd68))
* **kubeproxy:** runtime kubectl-access flag chart default + e2e case 7 (kill-switch v2) ([#91](https://github.com/7K-Inari/inari-release-bundle/issues/91)) ([1a150a8](https://github.com/7K-Inari/inari-release-bundle/commit/1a150a89b7368432e6d9cea80e155b98203a0763))
* **release:** centralize charts in inari-release-bundle + per-merge edge releases ([#54](https://github.com/7K-Inari/inari-release-bundle/issues/54)) ([65b30c1](https://github.com/7K-Inari/inari-release-bundle/commit/65b30c1cced4af9d8fcea202c9ede0f6d4ebbd75))

## [0.1.9](https://github.com/7K-Inari/inari-server/compare/inari-server-chart-v0.1.8...inari-server-chart-v0.1.9) (2026-09-24)


### Features

* **extensionhost:** UI extension registry, remoteEntry serving, extension-gateway tunnel ([#71](https://github.com/7K-Inari/inari-server/issues/71)) ([101214a](https://github.com/7K-Inari/inari-server/commit/101214aac396cfe478a7081db6580d0ab98e7870))

## [0.1.8](https://github.com/7K-Inari/inari-server/compare/inari-server-chart-v0.1.7...inari-server-chart-v0.1.8) (2026-09-19)


### Features

* **secrets:** Vault Kubernetes auth for the registration exchange ([#70](https://github.com/7K-Inari/inari-server/issues/70)) ([5f5183f](https://github.com/7K-Inari/inari-server/commit/5f5183f94c6926a5edd8467ae72cca15ad937960))

## [0.1.7](https://github.com/7K-Inari/inari-server/compare/inari-server-chart-v0.1.6...inari-server-chart-v0.1.7) (2026-09-14)


### Features

* RBAC mapping materialization (Keycloak groups → tenant ClusterRoles), ESO SecretStore delivery, policy update + team rename ([#64](https://github.com/7K-Inari/inari-server/issues/64)) ([c488b3f](https://github.com/7K-Inari/inari-server/commit/c488b3fbc3b5db40b5a54f69594d44ee7b4caa4f))

## [0.1.6](https://github.com/7K-Inari/inari-server/compare/inari-server-chart-v0.1.5...inari-server-chart-v0.1.6) (2026-09-10)


### Features

* **agentgateway:** deliver per-cluster OIDC client secret via Vault + ESO ([#35](https://github.com/7K-Inari/inari-server/issues/35)) ([bc80ac2](https://github.com/7K-Inari/inari-server/commit/bc80ac28504e3b3bf503f833a0f4504a2f9f0322))

## [0.1.5](https://github.com/7K-Inari/inari-server/compare/inari-server-chart-v0.1.4...inari-server-chart-v0.1.5) (2026-09-07)


### Features

* **charts:** dedicated agent-gateway hostname via route.agentHostnames ([#33](https://github.com/7K-Inari/inari-server/issues/33)) ([ffc9d13](https://github.com/7K-Inari/inari-server/commit/ffc9d134b5f82aa77a2f29dd8977cf8bbd045040))

## [0.1.4](https://github.com/7K-Inari/inari-server/compare/inari-server-chart-v0.1.3...inari-server-chart-v0.1.4) (2026-09-07)


### Bug Fixes

* agent install manifest drift + route ConnectRPC paths on the gateway chart ([#30](https://github.com/7K-Inari/inari-server/issues/30)) ([7cc505a](https://github.com/7K-Inari/inari-server/commit/7cc505a24d07c8887fd5c8e87d34b2d9b078ac37))

## [0.1.3](https://github.com/7K-Inari/inari-server/compare/inari-server-chart-v0.1.2...inari-server-chart-v0.1.3) (2026-09-03)


### Features

* **authz:** add platform-global type to OpenFGA model ([#25](https://github.com/7K-Inari/inari-server/issues/25)) ([830ab8b](https://github.com/7K-Inari/inari-server/commit/830ab8bfcdeb97a48c83d99fdd21781e37bd87f9))

## [0.1.2](https://github.com/7K-Inari/inari-server/compare/inari-server-chart-v0.1.1...inari-server-chart-v0.1.2) (2026-08-30)


### Bug Fixes

* **ci:** publish chart to repo-scoped GHCR path and make package public ([#23](https://github.com/7K-Inari/inari-server/issues/23)) ([92ad228](https://github.com/7K-Inari/inari-server/commit/92ad2281f5062c00dca3ad9ff702c3465e7060e7))

## [0.1.1](https://github.com/7K-Inari/inari-server/compare/inari-server-chart-v0.1.0...inari-server-chart-v0.1.1) (2026-08-28)


### Features

* add inari-server helm chart ([#20](https://github.com/7K-Inari/inari-server/issues/20)) ([721d593](https://github.com/7K-Inari/inari-server/commit/721d59340945a6a0f068f78fc4e61be4f3352cbf))

## Changelog
