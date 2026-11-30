# Changelog

## [0.4.0](https://github.com/roundhouse-is/what-if/compare/v0.3.0...v0.4.0) (2026-11-30)


### Features

* **decide:** add Kleene batch filter mode ([76f1105](https://github.com/roundhouse-is/what-if/commit/76f110570824ef6b9b98474efcb2e53cfe2d434c))
* **mcp:** add workflow triggers and skill rules ([56f9d66](https://github.com/roundhouse-is/what-if/commit/56f9d66f9f70318264a0f6d76fef9701a1b77ec5))
* **rerank:** accept structured JSON documents ([9d5762f](https://github.com/roundhouse-is/what-if/commit/9d5762fb44046cb6181dc15de6567bf68d800efc))
* **site:** add a uses section to the landing ([d040290](https://github.com/roundhouse-is/what-if/commit/d040290ff4d14296afb985a321f9452a6264e10c))
* **site:** show where what-if sits in agent work ([c848f3e](https://github.com/roundhouse-is/what-if/commit/c848f3eebf270d2b4db53224a01ba9b2697fcc9a))
* **wire:** normalize usage, tier, and 429 hint ([19c7b14](https://github.com/roundhouse-is/what-if/commit/19c7b1440526d8d838cd3b756cbb79eadf93dd20))

## [0.3.0](https://github.com/roundhouse-is/what-if/compare/v0.2.0...v0.3.0) (2026-11-29)


### Features

* **media:** configure modalities and local opt-out ([e6c271f](https://github.com/roundhouse-is/what-if/commit/e6c271f0525d0ab1c3d0d3c1a7503bc734469249))


### Bug Fixes

* **mcp:** accept JSON-encoded map and array args ([09602ea](https://github.com/roundhouse-is/what-if/commit/09602ea79765ddd5a1bcb1b375ee47ceef24c59a))


### Documentation

* **skill:** document missing modality fallbacks ([fe2ca05](https://github.com/roundhouse-is/what-if/commit/fe2ca051c6855cf5aaf8fbc0a2ab7edbb6b86aea))
* **skill:** tighten media and question guidance ([72b7d36](https://github.com/roundhouse-is/what-if/commit/72b7d3687360652ceb206afe0447b3f3c9975489))

## [0.2.0](https://github.com/roundhouse-is/what-if/compare/v0.1.0...v0.2.0) (2026-11-29)


### Features

* add Windows builds and path handling ([0921efd](https://github.com/roundhouse-is/what-if/commit/0921efd9b40f934d7fffbc84a1326a5b696327ea))
* **config:** add media and batch limit env vars ([faf505e](https://github.com/roundhouse-is/what-if/commit/faf505ea00fb678eba9509fdfd537a5fec1aa076))
* **media:** add opt-in remote fetch and uploads ([74d3178](https://github.com/roundhouse-is/what-if/commit/74d31786b311ed0a28ac184974b57d07260cfef9))
* **site:** add a pixel professor to the quote ([b56cb20](https://github.com/roundhouse-is/what-if/commit/b56cb2065b66a10e3d27e99f9823726a5f11b474))


### Bug Fixes

* **media:** simplify upload ID hex validation ([3d68e11](https://github.com/roundhouse-is/what-if/commit/3d68e1136bc111a5acb00a636c76d47d777494bf))

## 0.1.0 (2026-11-29)


### Features

* **auth:** add OAuth 2.1 and caller passthrough ([53d8145](https://github.com/roundhouse-is/what-if/commit/53d8145b2461925106a5eade329fee1fcf6abbfa))
* **cli:** add developer CLI and Agent Skill ([6cc2a97](https://github.com/roundhouse-is/what-if/commit/6cc2a97b3262d2c122bbd41d42d72fcba4c6b9d0))
* **core:** add config, tier resolver, and scoped media loader ([3e18fac](https://github.com/roundhouse-is/what-if/commit/3e18facdcda350906f2f44a88890d45876fa1d34))
* **engine:** add wire adapters and decide service ([61e78a5](https://github.com/roundhouse-is/what-if/commit/61e78a59a2fd0d8daffec2f918a1bb2fcd9e04eb))
* **mcp:** add stdio and HTTP MCP server ([b8121b7](https://github.com/roundhouse-is/what-if/commit/b8121b7f1ea3519f6ffa5269d052ce9339095dd6))
* **mcp:** serve bundled skill via Skills over MCP ([dc234a3](https://github.com/roundhouse-is/what-if/commit/dc234a392760c34f0589621c53d1355b46e43871))
* **site:** add brand assets, OKF theme, and site ([f7855e0](https://github.com/roundhouse-is/what-if/commit/f7855e0526e23be671c20ca7d770999a91449b40))
* **site:** align brand and theme with family ([0388095](https://github.com/roundhouse-is/what-if/commit/03880953fa46de0479b65bce0102cac20946b372))
* **site:** mention OAuth 2.1 and key passthrough ([3434c52](https://github.com/roundhouse-is/what-if/commit/3434c52051060ecdd01e4ad4728628e7fa71aa2e))
* **site:** serve from what-if.roundhouse.is ([e47895b](https://github.com/roundhouse-is/what-if/commit/e47895ba72e45380045453883651a879b2f34e55))


### Bug Fixes

* **ci:** avoid pipefail SIGPIPE in omni smoke test ([054f276](https://github.com/roundhouse-is/what-if/commit/054f276e36cf5a295bbce5f1ca5348dbe6302ac5))
* **ci:** fix release tag glob and site concurrency ([5518fc5](https://github.com/roundhouse-is/what-if/commit/5518fc5c77082ad6eb87458597ad417a693eaf70))
* **cli:** honor --model flag and scrub errors ([4d8785b](https://github.com/roundhouse-is/what-if/commit/4d8785b3d23e3257f09087794ce75ac4e034d128))
* **cli:** support choice option descriptions ([45bfeb3](https://github.com/roundhouse-is/what-if/commit/45bfeb3540dd6dd1f6cb23aced58eaa04c299ace))
* **engine:** harden model discovery and media sniff ([ae0aa69](https://github.com/roundhouse-is/what-if/commit/ae0aa693fe73d43f4326c42520d2ad26095606a8))
* **mcp:** fix what_if schema and lock_tiers enum ([0356d10](https://github.com/roundhouse-is/what-if/commit/0356d10cc6d4be0716d09c6d9123122fd193f02f))
* **media:** restrict raw MP3 sniff to Layer III ([eccbca9](https://github.com/roundhouse-is/what-if/commit/eccbca992e86c2fe5573844ea1342a54c41603db))
* resolve golangci-lint v2.15 findings ([57d46c7](https://github.com/roundhouse-is/what-if/commit/57d46c7af7ab06ea3336e5755acc7440915cec08))
* **wire:** handle mixed capabilities in /v1/models ([17b6d95](https://github.com/roundhouse-is/what-if/commit/17b6d958dde5d1f492694ec648ed38bf78dbb9fc))


### Documentation

* document OAuth 2.1 auth and key passthrough ([3dcc804](https://github.com/roundhouse-is/what-if/commit/3dcc804a4ae1de92dfd1d349b7037989871f1ff7))
* document Skills over MCP integration ([b01ce9c](https://github.com/roundhouse-is/what-if/commit/b01ce9c500eb9ff0505c1b613f9bfff655b1f0db))
* escape table pipes and complete reference ([273b23e](https://github.com/roundhouse-is/what-if/commit/273b23e85e576affba15abd2312589ece4df2088))
* **readme:** add links, install and HTTP auth ([792e28f](https://github.com/roundhouse-is/what-if/commit/792e28f6c817324e2e77872b8eabf77f37b0b497))
* **site:** build from the site root directory ([79a5adf](https://github.com/roundhouse-is/what-if/commit/79a5adf836091fb585ef3f8a25bf417be5ae8ad5))
* **site:** highlight Skills over MCP across docs ([c9630fc](https://github.com/roundhouse-is/what-if/commit/c9630fc230a16b5c6fd020c3227a4dd05a63064f))


### Build

* **deps:** bump library/golang from 1.26-alpine to 1.27-alpine ([fa1594c](https://github.com/roundhouse-is/what-if/commit/fa1594ca7b6683518d87e10184159ebd9f843bd1))
* **repo:** migrate module to roundhouse-is/what-if ([8a6ae35](https://github.com/roundhouse-is/what-if/commit/8a6ae357530ea58df1826dea18573a92f67d82a2))
* **site:** build and deploy on Cloudflare ([415298a](https://github.com/roundhouse-is/what-if/commit/415298af149e699ea6645fde77572b17412d760b))
* **site:** keep workers.dev on for preview URLs ([8680dee](https://github.com/roundhouse-is/what-if/commit/8680deeb2b16dfaf3403c286544f348c08710bb0))


### CI

* add lightweight containers and workflows ([e69329a](https://github.com/roundhouse-is/what-if/commit/e69329a2625fc41cca82ec1318884b1f915444f9))
* pin actions, add dependabot and release-please ([24266ee](https://github.com/roundhouse-is/what-if/commit/24266ee41439e64187504f5afb003eef3e094c1d))
* **release:** set initial-version to 0.1.0 ([a7f6a06](https://github.com/roundhouse-is/what-if/commit/a7f6a0653ec0b14521a0ae7c713c7dcf60b839a6))

## Changelog

All notable changes to this project will be documented in this file.

## Unreleased

- Initial `what-if` MCP server, developer CLI, omni-modal scoped media pipeline, standard System One / OpenAI Decisions / Rerank wire adapters, OKF v0.2 docs bundle, Cloudflare landing site, lightweight containers, and GitHub workflows.
