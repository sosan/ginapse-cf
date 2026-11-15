# SDD-020 — Release Process & Versioning

**Scope:** All versions  
**Theme:** How versions are cut, what goes in each, how to ship  
**Status:** ⬜ Process defined — not yet automated

---

## Versioning scheme

```
v{MAJOR}.{MINOR}.{PATCH}

MAJOR: breaking changes to IStore, IEmbedder, MCP tool signatures
MINOR: new features, new tools, new adapters (backwards compatible)
PATCH: bug fixes, documentation, performance improvements
```

### Version history

| Version | Status | Theme | Key features |
|---|---|---|---|
| v0.1.0 | ✅ Released | Foundation | 20 MCP tools, hybrid v4, decay, sync |
| v0.2.0 | 🔄 In progress | Cognitive | saliency, dedup, working memory, mem_pin |
| v0.3.0 | ⬜ Planned | Episodic | beliefs, consolidation, episode reconstruction |
| v0.4.0 | ⬜ Planned | Graph-first | graph retrieval, cross-encoder reranking |
| v0.5.0 | ⬜ Planned | Cognitive arch | topology, enrichment pipeline, multilevel embed |
| v1.0.0 | ⬜ Future | Stable | all v0.x features hardened, API stable |

---

## Pre-release checklist

### Code quality

```
□ All tests pass: npm run test
□ TypeScript compiles without errors: npm run typecheck
□ No TODOs or FIXMEs in new code
□ No console.log() in production code (use logger)
□ All new adapters implement full IStore contract
□ v0.2+ fields included in all adapter save() and stats()
□ Privacy: stripPrivate() called before embedding
□ SQL: parameterized queries (no string interpolation)
```

### Features

```
□ All tasks in SDD-015 for this version marked done
□ New MCP tools have Zod schemas and dispatch cases
□ Tool count test updated
□ New tools in SDD-008 API Reference
```

### Database migrations

```
□ Migration file created for all schema changes
□ Migration is idempotent (IF NOT EXISTS everywhere)
□ Migration tested on fresh database
□ Migration tested on existing v{N-1} database
□ Migration documented in SETUP.md
□ Migration listed in CHANGELOG
```

### Documentation

```
□ README.md: version badge updated
□ README.md: new tools in MCP Tools table
□ README.md: "What's new in vX.Y" section
□ SETUP.md: migration instructions
□ SETUP.md: new deployment options documented
□ All affected SDDs updated
□ CHANGELOG.md entry written
```

### Docker

```
□ docker-compose files tested on fresh machine
□ All services have healthchecks
□ Credentials use environment variables (no hardcoded values)
□ README updated with new docker-compose options
```

---

## Release steps

### 1. Create release branch

```bash
git checkout -b release/v0.2.0 main
```

### 2. Version bump

```bash
# Update package.json version
npm version minor --no-git-tag-version  # or patch/major

# Update version in worker.ts health response
# src/entrypoints/worker.ts:
return Response.json({ status: "ok", version: "0.2.0", ts: Date.now() });

# Update MCP server name
# src/mcp/server.ts:
const server = new Server({ name: "ginapse", version: "0.2.0" }, ...);
```

### 3. Write CHANGELOG entry

```markdown
## [0.2.0] — 2025-06-XX

### Added
- Semantic deduplication — prevents storing the same insight multiple times
  (per-ObsType cosine thresholds, configurable via skip_dedup)
- SaliencyEngine — 6-signal importance score orthogonal to Ebbinghaus decay
  (type_weight, relation_degree, project_centrality, revision_count,
   evidence_count, contradiction_count)
- IWorkingMemory interface with 3 adapters:
  InMemoryWorkingMemory (local), RedisWorkingMemory (self-hosted),
  DurableObjectWorkingMemory (Cloudflare)
- mem_pin tool — marks critical memories immune to decay archiving
- mem_working_set, mem_working_get, mem_working_flush tools
- TEIEmbedder — HuggingFace Text Embeddings Inference adapter
  (auto-batching, ONNX, multilingual models, Prometheus metrics)
- ClickHouseStore — unified IStore + IVectorStore adapter
- ScyllaStore — high-frequency write-path adapter
- HybridStore — routes CH reads + Scylla writes
- docker-compose.clickhouse-tei.yml — ClickHouse + TEI + Redis
- docker-compose.single-dc-tei.yml — full single-DC stack
- migrations/003_v0.2.sql — safe upgrade from v0.1

### Changed
- Archiving now requires BOTH low decay AND low saliency (previously: decay only)
- mem_save returns dedup metadata when observation is reinforced
- mem_search results include saliency and pinned fields
- mem_stats returns pinned_count, avg_saliency, reinforced_count
- mem_doctor warns if no memories are pinned (new check)
- runDecayJob returns skipped count (high-saliency protected)
- mem_session_start initializes working memory context
- mem_session_end flushes working memory staged saves

### Fixed
- D1Store: save() was missing v0.2 fields
- SQLiteStore: pinned coerced to boolean (was returning 0/1)
- ClickHouseStore: _rowToObs() handles missing v0.2 fields gracefully

### Migration
- Run migrations/003_v0.2.sql on existing databases
- See SETUP.md#migrate-from-v01-to-v02
```

### 4. Final test run

```bash
# Clean install
rm -rf node_modules && npm install

# Full test suite
npm run test

# Type check
npm run typecheck

# Integration tests (if available)
INTEGRATION_TESTS=true npm run test

# Manual smoke test
npm run serve &
curl http://localhost:7437/health
npm run save "Release test" "Testing v0.2.0 release"
npm run search "release test"
npm run doctor
```

### 5. Tag and push

```bash
git add -A
git commit -m "chore: release v0.2.0"
git tag -a v0.2.0 -m "v0.2.0 — Cognitive layer: saliency, dedup, working memory"
git push origin release/v0.2.0
git push origin v0.2.0
```

### 6. Merge to main

```bash
git checkout main
git merge release/v0.2.0 --no-ff -m "release: v0.2.0"
git push origin main
git branch -d release/v0.2.0
```

### 7. Deploy Cloudflare (if applicable)

```bash
# Deploy to CF Workers
npm run deploy

# Apply D1 migrations
npm run migrate:prod

# Verify
curl https://ginapse.YOUR_SUBDOMAIN.workers.dev/health
```

---

## Breaking change policy

### What constitutes a breaking change (requires MAJOR bump)

```
1. Removing an IStore method
2. Changing an IStore method signature
3. Removing an MCP tool
4. Changing an MCP tool's required input fields
5. Changing database schema in non-backwards-compatible way
6. Removing an environment variable that was previously supported
```

### What is NOT a breaking change

```
1. Adding new optional fields to MCP tool inputs
2. Adding new MCP tools
3. Adding new IStore methods with default implementations
4. Adding new columns to database (always with DEFAULT)
5. Adding new adapter implementations
6. Adding new optional environment variables
7. Improving performance of existing operations
```

### Deprecation process

```
1. Mark as deprecated in types.ts and API reference:
   /** @deprecated Use mem_new_tool instead. Will be removed in v1.0 */
   
2. Keep working for 2 minor versions after deprecation announcement
   
3. Log warning when deprecated tool is called:
   console.warn("[ginapse] mem_old_tool is deprecated, use mem_new_tool");
   
4. Remove in next major version
```

---

## Compatibility matrix

### Adapter compatibility with core versions

| Core version | SQLiteStore | D1Store | ClickHouseStore | PostgresStore |
|---|---|---|---|---|
| v0.1.x | ✅ | ✅ | ✅ | ✅ |
| v0.2.x | ✅ (with 003 migration) | ✅ (with 003 migration) | ✅ (v0.2 fields) | ⚠️ (partial) |
| v0.3.x | ⬜ | ⬜ | ⬜ | ⬜ |

### Migration compatibility

| From version | To version | Migration file | Breaking? |
|---|---|---|---|
| v0.1.x | v0.2.x | 003_v0.2.sql | No (ADD COLUMN only) |
| v0.2.x | v0.3.x | 004_v0.3.sql (planned) | No |
| v0.3.x | v0.4.x | 005_v0.4.sql (planned) | No |

---

## Hotfix process

For urgent bug fixes in a released version:

```bash
# Branch from the tag, not from main
git checkout -b hotfix/v0.2.1 v0.2.0

# Fix the bug
# Write a test that demonstrates the fix

# Version bump (patch)
npm version patch --no-git-tag-version

# Tag
git tag -a v0.2.1 -m "hotfix: description of fix"

# Push tag
git push origin v0.2.1

# Cherry-pick to main
git checkout main
git cherry-pick <commit-hash>
git push origin main
```

---

## npm publishing (future)

When the project is ready for npm distribution:

```bash
# package.json additions:
{
  "name": "ginapse-cf",
  "version": "0.2.0",
  "main": "dist/entrypoints/local.js",
  "bin": {
    "ginapse-cf": "dist/entrypoints/local.js"
  },
  "files": [
    "dist/",
    "migrations/",
    "README.md",
    "SETUP.md"
  ]
}

# Build and publish
npm run build   # tsc → dist/
npm publish     # publishes to npm registry
```

Users would then install with:
```bash
npm install -g ginapse-cf
ginapse-cf mcp  # starts MCP stdio server
```

---

## Changelog format

We use [Keep a Changelog](https://keepachangelog.com/) format:

```markdown
# Changelog

## [Unreleased]

## [0.2.0] — 2025-06-XX
### Added
### Changed
### Fixed
### Deprecated
### Removed
### Security

## [0.1.0] — 2025-05-XX
### Added
- Initial release
```

---

## Release cadence targets

| Version | Target | Rationale |
|---|---|---|
| v0.2.0 | Current sprint (1-2 weeks) | Most tasks are fixes/completions |
| v0.3.0 | 4-6 weeks after v0.2 | ConsolidationPipeline is complex |
| v0.4.0 | 6-8 weeks after v0.3 | Cross-encoder reranking needs TEI upgrade |
| v0.5.0 | 8-12 weeks after v0.4 | Cognitive architecture is exploratory |
| v1.0.0 | 6 months after v0.5 | API stability, documentation, npm publish |
