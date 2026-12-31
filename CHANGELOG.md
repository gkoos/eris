# Changelog

All notable changes to this project will be documented in this file.

## [1.15.1](https://github.com/gkoos/eris/compare/v1.15.0...v1.15.1) (2026-12-31)


### Bug Fixes

* correct CLI and MCP attribute examples and align Eris documentation ([#128](https://github.com/gkoos/eris/issues/128)) ([8db0413](https://github.com/gkoos/eris/commit/8db04133c35ec2f5c78d7e98329dd71204a689be))

## [1.15.0](https://github.com/gkoos/eris/compare/v1.14.0...v1.15.0) (2026-12-31)


### Features

* **jira:** add the Jira Cloud source ([#126](https://github.com/gkoos/eris/issues/126)) ([b21de5c](https://github.com/gkoos/eris/commit/b21de5cd512ab5d964d80644784970047bb560e4))

## [1.14.0](https://github.com/gkoos/eris/compare/v1.13.1...v1.14.0) (2026-12-31)


### Features

* **api:** normalize document metadata and move connector fields into… ([#124](https://github.com/gkoos/eris/issues/124)) ([25ce03c](https://github.com/gkoos/eris/commit/25ce03c6549b32c51805f1c813d198b02de4f951))

## [1.13.1](https://github.com/gkoos/eris/compare/v1.13.0...v1.13.1) (2026-12-30)


### Bug Fixes

* **mcp:** validate optional integer arguments ([#119](https://github.com/gkoos/eris/issues/119)) ([64dc9c3](https://github.com/gkoos/eris/commit/64dc9c30b93f66cd26bf86db4074a5be78c7fccf))

## [1.13.0](https://github.com/gkoos/eris/compare/v1.12.0...v1.13.0) (2026-12-30)


### Features

* pin a GitHub source to a commit ([#121](https://github.com/gkoos/eris/issues/121)) ([0d282ce](https://github.com/gkoos/eris/commit/0d282ce484087e4722de95ef28b8aa0cc73bd2a1))

## [1.12.0](https://github.com/gkoos/eris/compare/v1.11.0...v1.12.0) (2026-12-28)


### Features

* fold eris-connectors and eris-mcp into the eris repository ([#110](https://github.com/gkoos/eris/issues/110)) ([38e6dcc](https://github.com/gkoos/eris/commit/38e6dcc735523362178f6a5cfa6b70b84c0b2be7))

## [1.11.0](https://github.com/gkoos/eris/compare/v1.10.0...v1.11.0) (2026-12-27)


### Features

* add a staged rebuild CLI that fills one replacement per source ([#108](https://github.com/gkoos/eris/issues/108)) ([a0c2ff8](https://github.com/gkoos/eris/commit/a0c2ff8bc22b4ed0f9cace20dc59f972040783a7))

## [1.10.0](https://github.com/gkoos/eris/compare/v1.9.0...v1.10.0) (2026-12-27)


### Features

* expose the indexed revision across queries and documents ([#106](https://github.com/gkoos/eris/issues/106)) ([48d62c1](https://github.com/gkoos/eris/commit/48d62c1800c145cb422447f40d8ce81bb0dafadb))

## [1.9.0](https://github.com/gkoos/eris/compare/v1.8.0...v1.9.0) (2026-12-27)


### Features

* index a Confluence site directly ([#103](https://github.com/gkoos/eris/issues/103)) ([d4226c9](https://github.com/gkoos/eris/commit/d4226c9944a61fa47fdf1c44f55d22efc9df4586))
* index a GitHub repository branch ([#101](https://github.com/gkoos/eris/issues/101)) ([a4bc6c3](https://github.com/gkoos/eris/commit/a4bc6c3b5bc028ac03c3ec5eb561f190f76d2267))

## [1.8.0](https://github.com/gkoos/eris/compare/v1.7.0...v1.8.0) (2026-12-26)


### Features

* index a single file as a source ([#100](https://github.com/gkoos/eris/issues/100)) ([27c94d5](https://github.com/gkoos/eris/commit/27c94d57386875aee82e92f041d06de1150d06fe))
* index an empty folder as an empty source and keep documents below vanished paths ([#98](https://github.com/gkoos/eris/issues/98)) ([afd8121](https://github.com/gkoos/eris/commit/afd8121c42758423dcf913822c5ec9f7947e1b2a))
* keep the earlier version of export pages that cannot be read and validate manifests on load ([#99](https://github.com/gkoos/eris/issues/99)) ([0dc20ae](https://github.com/gkoos/eris/commit/0dc20ae23908864282192dac1ff3758a5a1056c2))
* keep the earlier version of local files that cannot be read ([#97](https://github.com/gkoos/eris/issues/97)) ([1f92c0f](https://github.com/gkoos/eris/commit/1f92c0f8515b2f00b17a7a02aafe0a925d93b134))
* leave the index's own files out of local scans ([#95](https://github.com/gkoos/eris/issues/95)) ([b35c017](https://github.com/gkoos/eris/commit/b35c017c2fb3f6766f0e1a87152e668c8f5af8d4))

## [1.7.0](https://github.com/gkoos/eris/compare/v1.6.0...v1.7.0) (2026-12-26)


### Features

* add scoped index refresh ([#89](https://github.com/gkoos/eris/issues/89)) ([8bd4405](https://github.com/gkoos/eris/commit/8bd4405df4026c499588d09c0820bd26d61e1ceb))
* add source types and per-source state ([#92](https://github.com/gkoos/eris/issues/92)) ([bcbfe6a](https://github.com/gkoos/eris/commit/bcbfe6a30b44c3df647d32cbc4a3392aa5e628b1))
* publish index runs atomically ([#91](https://github.com/gkoos/eris/issues/91)) ([ac5c192](https://github.com/gkoos/eris/commit/ac5c19237581e572649c84de873b8f937fa07e1c))
* rebuild into a replacement index and keep unreadable items ([#93](https://github.com/gkoos/eris/issues/93)) ([e7dd879](https://github.com/gkoos/eris/commit/e7dd879a18f3a9235fae6d9c55227455f7d2207d))

## [1.6.0](https://github.com/gkoos/eris/compare/v1.5.0...v1.6.0) (2026-12-17)


### Features

* rename project to Eris ([#87](https://github.com/gkoos/eris/issues/87)) ([e2642c5](https://github.com/gkoos/eris/commit/e2642c5b3d350ea734ad5d59dcb8aaccc95751db))

## [1.5.0](https://github.com/gkoos/confluence2md-indexer/compare/v1.4.1...v1.5.0) (2026-12-17)


### Features

* store document content and sections, add document command and m… ([#84](https://github.com/gkoos/confluence2md-indexer/issues/84)) ([2144afa](https://github.com/gkoos/confluence2md-indexer/commit/2144afa5531baae866f650526c29e149a6e60105))

## [1.4.1](https://github.com/gkoos/confluence2md-indexer/compare/v1.4.0...v1.4.1) (2026-11-29)


### Bug Fixes

* **pdf:** keep a deadline's interrupt from racing the calls into PDFium ([#79](https://github.com/gkoos/confluence2md-indexer/issues/79)) ([933a680](https://github.com/gkoos/confluence2md-indexer/commit/933a68091cdb351e7d01b01c18a9cec2b07d6958))

## [1.4.0](https://github.com/gkoos/confluence2md-indexer/compare/v1.3.0...v1.4.0) (2026-11-29)


### Features

* index PDF, Word, OpenDocument, PowerPoint, Excel and RTF documents ([#77](https://github.com/gkoos/confluence2md-indexer/issues/77)) ([2cca3f7](https://github.com/gkoos/confluence2md-indexer/commit/2cca3f72700fdad82759be92c84dca18507e668f))

## [1.3.0](https://github.com/gkoos/confluence2md-indexer/compare/v1.2.0...v1.3.0) (2026-11-27)


### Features

* **api:** list space keys through indexerapi.Spaces ([#75](https://github.com/gkoos/confluence2md-indexer/issues/75)) ([34a6bb6](https://github.com/gkoos/confluence2md-indexer/commit/34a6bb68efe631d42ab63c793006e8e977912396))

## [1.2.0](https://github.com/gkoos/confluence2md-indexer/compare/v1.1.0...v1.2.0) (2026-11-27)


### Features

* **stats:** report documents and chunks per source ([#73](https://github.com/gkoos/confluence2md-indexer/issues/73)) ([bbc9899](https://github.com/gkoos/confluence2md-indexer/commit/bbc989995a57ba2a5bfdd9561a69ec14c3e17dab))

## [1.1.0](https://github.com/gkoos/confluence2md-indexer/compare/v1.0.0...v1.1.0) (2026-11-27)


### Features

* **api:** expose configuration settings through indexerapi ([#71](https://github.com/gkoos/confluence2md-indexer/issues/71)) ([d0a0a70](https://github.com/gkoos/confluence2md-indexer/commit/d0a0a70db6a9ce6fa658b4204264bbd477bdd3d6))

## [1.0.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.9.1...v1.0.0) (2026-11-27)


### ⚠ BREAKING CHANGES

* schema version 2 and prefixed document ids; an existing index must be rebuilt with --rebuild. IndexRequest takes Sources instead of Folder, and the index JSON output reports sources instead of inputFolder and metadataPath.

### Features

* filter and facet query results by source ([#66](https://github.com/gkoos/confluence2md-indexer/issues/66)) ([6f7ed0a](https://github.com/gkoos/confluence2md-indexer/commit/6f7ed0abffb0b6a2bf3a76767c1a86d3df45554e))
* index plain folders of Markdown and text files as a files source ([#70](https://github.com/gkoos/confluence2md-indexer/issues/70)) ([3d375c4](https://github.com/gkoos/confluence2md-indexer/commit/3d375c46eafe14d58187750f004454c168cdca4a))
* index several sources into one database ([#64](https://github.com/gkoos/confluence2md-indexer/issues/64)) ([0e279fb](https://github.com/gkoos/confluence2md-indexer/commit/0e279fba9bb926dadb39ed8007a0d5a37f3bd6ff))
* remove one source from an index with --remove-source ([#68](https://github.com/gkoos/confluence2md-indexer/issues/68)) ([a9067d6](https://github.com/gkoos/confluence2md-indexer/commit/a9067d62cd7a5738d66c0811e37a0b72e1b34fe8))
* report index progress as JSON events with --progress ([#67](https://github.com/gkoos/confluence2md-indexer/issues/67)) ([30e6675](https://github.com/gkoos/confluence2md-indexer/commit/30e6675ce07a00aaf47116276d7a364290ffb35a))
* weight query results by source ([#69](https://github.com/gkoos/confluence2md-indexer/issues/69)) ([1d21a00](https://github.com/gkoos/confluence2md-indexer/commit/1d21a003feab16c4988c7a664967b2c51f630859))

## [0.9.1](https://github.com/gkoos/confluence2md-indexer/compare/v0.9.0...v0.9.1) (2026-11-27)


### Bug Fixes

* **db:** WAL mode, busy timeout and a cross-process lock for rebuild ([#62](https://github.com/gkoos/confluence2md-indexer/issues/62)) ([4e23ca9](https://github.com/gkoos/confluence2md-indexer/commit/4e23ca9d12faa3c0e57aea1c7bcb379c2542ebc1))

## [0.9.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.8.0...v0.9.0) (2026-10-21)


### Features

* **index:** add --fail-if-stale ([#57](https://github.com/gkoos/confluence2md-indexer/issues/57)) ([69456b1](https://github.com/gkoos/confluence2md-indexer/commit/69456b154c70ac553bc752ec6b67e2b853327879)), closes [#33](https://github.com/gkoos/confluence2md-indexer/issues/33)

## [0.8.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.7.0...v0.8.0) (2026-10-21)


### Features

* **embedding:** opt-in context header for document embeddings ([#54](https://github.com/gkoos/confluence2md-indexer/issues/54)) ([cbab1cf](https://github.com/gkoos/confluence2md-indexer/commit/cbab1cf01872c765a9512bbab71bd2bb688aaac8)), closes [#30](https://github.com/gkoos/confluence2md-indexer/issues/30)


### Bug Fixes

* **db:** index the heading breadcrumb in chunks_fts ([#56](https://github.com/gkoos/confluence2md-indexer/issues/56)) ([c7dc9ce](https://github.com/gkoos/confluence2md-indexer/commit/c7dc9ce8120b421cc5e05469c48132726916afbf)), closes [#53](https://github.com/gkoos/confluence2md-indexer/issues/53)

## [0.7.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.6.0...v0.7.0) (2026-10-21)


### Features

* **api:** expose indexerapi.Stats ([#50](https://github.com/gkoos/confluence2md-indexer/issues/50)) ([168e11d](https://github.com/gkoos/confluence2md-indexer/commit/168e11d0479ffdc453cac2f367e641998802cfff))

## [0.6.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.5.3...v0.6.0) (2026-10-21)


### Features

* **query:** shape query results with parent filters, grouping and facets ([#48](https://github.com/gkoos/confluence2md-indexer/issues/48)) ([4a2f0d8](https://github.com/gkoos/confluence2md-indexer/commit/4a2f0d8c194c58e46d7cbe4bfde89c5357692212)), closes [#35](https://github.com/gkoos/confluence2md-indexer/issues/35)

## [0.5.3](https://github.com/gkoos/confluence2md-indexer/compare/v0.5.2...v0.5.3) (2026-10-21)


### Performance Improvements

* **db:** stream vector candidates and hydrate after ranking ([#46](https://github.com/gkoos/confluence2md-indexer/issues/46)) ([ba75ddf](https://github.com/gkoos/confluence2md-indexer/commit/ba75ddf07a5a2794985ee8b07d67a5bdbed05009)), closes [#27](https://github.com/gkoos/confluence2md-indexer/issues/27)

## [0.5.2](https://github.com/gkoos/confluence2md-indexer/compare/v0.5.1...v0.5.2) (2026-10-20)


### Bug Fixes

* **indexer:** require a space after # for headings ([#43](https://github.com/gkoos/confluence2md-indexer/issues/43)) ([20a26b4](https://github.com/gkoos/confluence2md-indexer/commit/20a26b4f9e8900db9f1e8f1b0a7b5f33cf53c6f2)), closes [#25](https://github.com/gkoos/confluence2md-indexer/issues/25)

## [0.5.1](https://github.com/gkoos/confluence2md-indexer/compare/v0.5.0...v0.5.1) (2026-10-20)


### Bug Fixes

* **indexer:** accept a numeric confluence_parent_id in metadata.json ([#41](https://github.com/gkoos/confluence2md-indexer/issues/41)) ([eb54649](https://github.com/gkoos/confluence2md-indexer/commit/eb546494fb1e11796a600ec24e378bb224c6b997))

## [0.5.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.4.0...v0.5.0) (2026-09-20)


### Features

* **cli:** report the build through --version and on startup ([b339d54](https://github.com/gkoos/confluence2md-indexer/commit/b339d54efdeb613e56517dd952f6117f6a6c33d7))
* **metadata:** index crawler metadata and filter queries by it ([ee17211](https://github.com/gkoos/confluence2md-indexer/commit/ee172118a5dd4573609aad7fdfba0b15dc92e20b))
* **metadata:** index, filter and rank by crawler metadata ([4d681aa](https://github.com/gkoos/confluence2md-indexer/commit/4d681aa2f753dec3082b1a4605cd42ef57fa0834))
* **query:** add metadata ranking priors and a query section for retrieval defaults ([18a2f71](https://github.com/gkoos/confluence2md-indexer/commit/18a2f7172de309b1a2ca744d7381a005b9a77b2f))
* **stats:** report metadata coverage and crawl freshness ([3ebb8f4](https://github.com/gkoos/confluence2md-indexer/commit/3ebb8f4136649341526b048194df9b08887ede28))


### Bug Fixes

* **indexer:** stop reading headings inside fenced code blocks ([608a7e5](https://github.com/gkoos/confluence2md-indexer/commit/608a7e5bbc036c42c69d8daed05818e36fdc6f7e))


### Reverts

* metadata retrieval squash ([#18](https://github.com/gkoos/confluence2md-indexer/issues/18)) ([d96f5c2](https://github.com/gkoos/confluence2md-indexer/commit/d96f5c2b5419d669d9e5d7d62b0ba12fb7cb0a9a))

## [0.4.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.3.0...v0.4.0) (2026-09-20)


### Features

* **config:** add an optional YAML config file for db and embedding settings ([1d063c6](https://github.com/gkoos/confluence2md-indexer/commit/1d063c6381ffd09776d77a7cac85b670892e8f5a))

## [0.3.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.2.0...v0.3.0) (2026-09-20)


### Features

* **embedding:** add pluggable embedding providers, embedding flags and an offline vector smoke gate ([0600236](https://github.com/gkoos/confluence2md-indexer/commit/0600236cd32b3e60a03575308877601de167927a))

## [0.2.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.1.2...v0.2.0) (2026-07-08)


### Features

* **indexerapi:** add pkg query entrypoint and route service query through it ([#4](https://github.com/gkoos/confluence2md-indexer/issues/4)) ([21ff685](https://github.com/gkoos/confluence2md-indexer/commit/21ff68570c9b63f03a9d8b7291bbef82d527263d))

## [0.1.2](https://github.com/gkoos/confluence2md-indexer/compare/v0.1.1...v0.1.2) (2026-07-07)


### Bug Fixes

* **release:** track cli entrypoint and narrow binary ignore rules ([#2](https://github.com/gkoos/confluence2md-indexer/issues/2)) ([b2bfa2c](https://github.com/gkoos/confluence2md-indexer/commit/b2bfa2c10c8b9db5520343cc70444364e1d96644))

## [0.1.1](https://github.com/gkoos/confluence2md-indexer/compare/v0.1.0...v0.1.1) (2026-07-07)


### Bug Fixes

* **ci:** align release workflows and bump go patch version ([6865c93](https://github.com/gkoos/confluence2md-indexer/commit/6865c93a5669bcc5a081ae27525df37960a35b24))
* **ci:** resolve lint failures and bump Go to 1.25.11 ([9482d50](https://github.com/gkoos/confluence2md-indexer/commit/9482d500b20ce0cdfde922b75f600b258afb09e5))
* **lint:** handle deferred rows close in chunk window query ([5354b69](https://github.com/gkoos/confluence2md-indexer/commit/5354b690b0392962cd3a63a33ecac78b45a1aef8))

## [Unreleased]

- Phase 4 delivery: embeddings persistence, lexical/vector retrieval, hybrid fusion, and query execution wiring.
- Phase 5 quality hardening: added query fusion tests, DB retrieval/filtering tests, and CLI query output integration tests.
- Phase 6 release readiness: coverage gate task and CI enforcement, expanded reproducible release matrix, and end-to-end golden JSON contract tests.
- Coverage uplift: added embedding, logging, and coveragecheck unit tests; raised enforced coverage baseline to 70%.
- Phase 7 retrieval UX completion: implemented `--expand` context stitching for query results, added context-range diagnostics in explain output, and added DB/query/CLI tests for expansion behavior.
- Phase 8 contract and paging: added `schemaVersion` to JSON outputs and deterministic query pagination via `--offset` and `--limit`, with updated contract tests and golden fixtures.
- Service-first completion: moved index and stats execution behind `internal/service` APIs, aligned query/index/stats on the same service-backed command pattern, and kept CLI as a thin validation/output adapter.
