# Changelog

## [0.6.0](https://github.com/roundhouse-is/what-if/compare/v0.5.1...v0.6.0) (2026-12-19)


### Features

* **cli:** install agent skill via what-if init ([d5006dd](https://github.com/roundhouse-is/what-if/commit/d5006ddb5e61f5e05c2557b631f05c59b4b3af19))
* **mcp:** sharpen tool and server trigger text ([6b387df](https://github.com/roundhouse-is/what-if/commit/6b387dffd087e4de0aed2f30bf789da50cbf0a85))
* **skills:** rewrite skill for agent discovery ([7845e38](https://github.com/roundhouse-is/what-if/commit/7845e389de3b5a270f6ab855613702e6f4b13584))


### Bug Fixes

* **auth:** gate X-Forwarded-Proto behind config ([16d7e64](https://github.com/roundhouse-is/what-if/commit/16d7e648993280225913d17d832bb770389c49a5))
* **cli:** fail closed pre-tool-use hook on exit 2 ([7c9a410](https://github.com/roundhouse-is/what-if/commit/7c9a410b44129d499bffc6624db7ed4b0879f4a5))
* **cli:** match release assets in actions recipe ([d5a4a47](https://github.com/roundhouse-is/what-if/commit/d5a4a47784d520997acbe34db86bc83259032d32))
* **decide:** cancel fan-out on error or cancel ([03e1bcb](https://github.com/roundhouse-is/what-if/commit/03e1bcb27b599ce5515126d21239bf1e37b86c8d))
* **mcpserver:** omit redacted config from healthz ([1e5d21a](https://github.com/roundhouse-is/what-if/commit/1e5d21a4edc06da8f1878da9a10fa0bd957a17c3))
* **media:** block special CIDRs and split timeout ([4abf985](https://github.com/roundhouse-is/what-if/commit/4abf9852ae33b1b26d8e82c29d1fa01f0546ac70))
* **media:** use os.OpenRoot and cap total bytes ([54a2caa](https://github.com/roundhouse-is/what-if/commit/54a2caae80dfb44a58c43a8ec2067e243dc1648b))
* **wire:** match OpenAI answers by name ([8d2b0b0](https://github.com/roundhouse-is/what-if/commit/8d2b0b0f0aae94a0168aebd0a38fd170cd33d475))
* **wire:** strip span text in VCR cassettes ([22939bc](https://github.com/roundhouse-is/what-if/commit/22939bcc63035b295d135bac596690405c282d67))


### Documentation

* align ffmpeg timeout and init MCP snippet ([238e2cb](https://github.com/roundhouse-is/what-if/commit/238e2cb08908f437e681da0a41889db6951f51e7))
* document skill install and agent triggers ([30a99f4](https://github.com/roundhouse-is/what-if/commit/30a99f42c9b95afa8881936f165931c57eac1b11))


### CI

* **deps:** bump googleapis/release-please-action from 5.0.0 to 5.0.2 ([17d2415](https://github.com/roundhouse-is/what-if/commit/17d2415cd70a8745965d0a259db195a28d4ccd44))

## [0.5.1](https://github.com/roundhouse-is/what-if/compare/v0.5.0...v0.5.1) (2026-12-08)


### Documentation

* rework guides with visuals and callouts ([b556126](https://github.com/roundhouse-is/what-if/commit/b55612604c6a052b6deeb5be87da5e201a035ae0))
* use git log in filter usage example ([38de713](https://github.com/roundhouse-is/what-if/commit/38de7132d615c0279a17e77b4d5a803a77828136))


### Build

* **deps:** bump library/alpine from 3.24 to 3.25 ([644d992](https://github.com/roundhouse-is/what-if/commit/644d99269f4968c600e1ebd01a03b74ee204b651))

## [0.5.0](https://github.com/roundhouse-is/what-if/compare/v0.4.0...v0.5.0) (2026-12-01)


### Features

* **audit:** add opt-in NDJSON decision ledger ([2ac2a64](https://github.com/roundhouse-is/what-if/commit/2ac2a6402b3a1254f19aa40474a7d78fbd097761))
* **cli:** add --span flag and terminal highlights ([10492ee](https://github.com/roundhouse-is/what-if/commit/10492ee13c6e23e2161d1f395bcf7c06b06ba361))
* **cli:** add streaming what-if filter command ([6d0de68](https://github.com/roundhouse-is/what-if/commit/6d0de68e8bd39f88e878be5dca2af988064236ed))
* **cli:** add what-if init client and recipe gen ([32290f6](https://github.com/roundhouse-is/what-if/commit/32290f6a3174a865dc05f8511c8d624547bc0353))
* **decide:** add opt-in tier cascading ([a21e8ce](https://github.com/roundhouse-is/what-if/commit/a21e8ce8c4e540ffacf16fbd74892ea85c116dcf))
* **decide:** add packs, when masking, and funnel ([7ff0cf1](https://github.com/roundhouse-is/what-if/commit/7ff0cf1eabb7e993656230522971e01c5a2eb029))
* **eval:** add golden-set calibration evaluator ([c69e6e5](https://github.com/roundhouse-is/what-if/commit/c69e6e5b1457b767a70babcd813ba323f8f17722))
* **lint:** add question design linter ([12b7091](https://github.com/roundhouse-is/what-if/commit/12b709110e215fd86f9a6ac48d78a304954b9767))
* **mcp:** expose packs and pack:// resources ([cfe0637](https://github.com/roundhouse-is/what-if/commit/cfe063771d720a35099fe2119a229f212e02737d))
* **pack:** add TOML/JSON decision packs and expr ([4a3dd54](https://github.com/roundhouse-is/what-if/commit/4a3dd54e147413fb8d09811fb9e5a462d0a2fc18))
* **quorum:** add opt-in multi-model consensus ([7c9141d](https://github.com/roundhouse-is/what-if/commit/7c9141d0027dcbacd4d8e23171bdb2bc86e42598))
* **site:** show hooks and filter on the landing ([02ecdbe](https://github.com/roundhouse-is/what-if/commit/02ecdbe30453708c8d4c6b4d5aa45d065235cde2))
* **skills:** add progressive disclosure references ([5e9adee](https://github.com/roundhouse-is/what-if/commit/5e9adee83428680afda48b3da219c012fe9d68c1))
* **telemetry:** add /_/metrics and OTLP traces ([c0363fa](https://github.com/roundhouse-is/what-if/commit/c0363fac163dd9711b5277d99f84ed8d65e7cf4a))
* **what-if:** add baseline deltas and sensitivity ([e3ceb20](https://github.com/roundhouse-is/what-if/commit/e3ceb2099caf5fcfaa7e6afe1bd40f5e7568a42b))
* **wire:** add VCR record/replay and local cache ([cd59360](https://github.com/roundhouse-is/what-if/commit/cd59360df2d8c7630ef66610fc64952c3294b282))


### Documentation

* add usage examples and CLI demo outputs ([c8ec5a9](https://github.com/roundhouse-is/what-if/commit/c8ec5a918fa48a8e3451c3b26f2307802d244555))
* document cascading, filter, spans, deltas ([0af6d38](https://github.com/roundhouse-is/what-if/commit/0af6d3864a20884bdfdf8cd0a493816c69ca51dd))
* document packs, metrics, traces, and audit ([3a487dc](https://github.com/roundhouse-is/what-if/commit/3a487dc4bd40235591908b14ab9ce1c8ad853dac))
* document quorums, init, and hook recipes ([587bdee](https://github.com/roundhouse-is/what-if/commit/587bdee27451bb54924800d74f4a371a2b09d087))
* document VCR, cache, eval, and lint ([6adab25](https://github.com/roundhouse-is/what-if/commit/6adab250d625ebccce46ac8a76b1f1b045a261ca))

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
