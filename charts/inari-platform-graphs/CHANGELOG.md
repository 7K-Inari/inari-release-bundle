# Changelog

## [0.3.0-rc.4](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-graphs-v0.3.0-rc.3...inari-platform-graphs-v0.3.0-rc.4) (2026-12-16)


### Bug Fixes

* **inari-server:** refresh stable release v4.1.6 ([1ffffde](https://github.com/7K-Inari/inari-release-bundle/commit/1ffffde2a637541be0f629dee3bdb518ec1ae9fc))
* **inari-server:** refresh stable release v4.1.7 ([657b418](https://github.com/7K-Inari/inari-release-bundle/commit/657b418c6dc0f6938092062d621ac334a1f9d9eb))

## [0.3.0-rc.3](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-graphs-v0.3.0-rc.2...inari-platform-graphs-v0.3.0-rc.3) (2026-12-15)


### Bug Fixes

* **release:** record deterministic package provenance ([5168bd5](https://github.com/7K-Inari/inari-release-bundle/commit/5168bd5f711ad49db3484d8c08408e04d0b36a86))
* **release:** record deterministic package provenance ([b880413](https://github.com/7K-Inari/inari-release-bundle/commit/b880413ae7f51e89c67d81428dbb661063e93cdb))

## [0.3.0-rc.2](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-graphs-v0.3.0-rc.1...inari-platform-graphs-v0.3.0-rc.2) (2026-12-15)


### Bug Fixes

* **inari-server:** refresh stable release v4.1.5 ([c2ee904](https://github.com/7K-Inari/inari-release-bundle/commit/c2ee904554b01cab8a4e2c1833f63f585960c4dc))

## [0.3.0-rc.1](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-graphs-v0.2.0...inari-platform-graphs-v0.3.0-rc.1) (2026-12-09)


### Features

* **release:** add bundle-only RC cadence and pinned E2E ([7729766](https://github.com/7K-Inari/inari-release-bundle/commit/7729766aff7a5dfe484505d33786938dd6379d9b))


### Bug Fixes

* **charts:** double-space release-please marker comments for yamllint ([e6a1c8c](https://github.com/7K-Inari/inari-release-bundle/commit/e6a1c8cb68f6b58a0832863b988e979b7a854188))
* **inari-server:** refresh stable release v4.1.2 ([673ebb2](https://github.com/7K-Inari/inari-release-bundle/commit/673ebb2dfead14a562047d4ebc845473253609ee))
* **inari-server:** refresh stable release v4.1.3 ([70e95d0](https://github.com/7K-Inari/inari-release-bundle/commit/70e95d06f792af1997ddd7edd51f12647c063178))
* **inari-server:** refresh stable release v4.1.4 ([0ac136d](https://github.com/7K-Inari/inari-release-bundle/commit/0ac136d45e38537759f94e69c0f835ed6fabe4d0))
* **release:** limit RC cadence to bundle charts ([951414a](https://github.com/7K-Inari/inari-release-bundle/commit/951414a11bc0b646a606e38f224b2be7303f1441))
* **release:** open immutable bundle RC window ([680d7c8](https://github.com/7K-Inari/inari-release-bundle/commit/680d7c8857f6aaf85f1189109586682110b39a3d))
* **release:** open immutable bundle RC window ([762b47d](https://github.com/7K-Inari/inari-release-bundle/commit/762b47d1e469be014a7627632a7de6782f2b4870))

## [0.2.0](https://github.com/7K-Inari/inari-release-bundle/compare/inari-platform-graphs-v0.1.0...inari-platform-graphs-v0.2.0) (2026-11-13)


### ⚠ BREAKING CHANGES

* **gitops:** existing hubs must delete the platform.inari.io CRs and CRDs directly (no adoption/migration — D7, pre-release); see the Phase 4 task report for the teardown runbook.

### Features

* close hub gitops gap + tenantnamespace RGD and Keycloak claims ([#103](https://github.com/7K-Inari/inari-release-bundle/issues/103)) ([015d60f](https://github.com/7K-Inari/inari-release-bundle/commit/015d60fe62c29552528b5c14154f3ae246595615))
* **gitops:** remove the inari-operator Applications from the hub (operator sunset Phase 4) ([#116](https://github.com/7K-Inari/inari-release-bundle/issues/116)) ([91d4749](https://github.com/7K-Inari/inari-release-bundle/commit/91d47495bc1e757b2ebae152341993bfc51418aa))
* **keycloak:** migrate realm/client management to provider-keycloak (operator sunset Phase 3) ([#115](https://github.com/7K-Inari/inari-release-bundle/issues/115)) ([baf9a12](https://github.com/7K-Inari/inari-release-bundle/commit/baf9a12288d67b1678bf7586d9e493f242868f40))
