# SDD-018 — Contributing Guide

**Scope:** All versions  
**Theme:** How to contribute code, adapters, tests, docs  
**Status:** ✅ Ready for contributors

---

## Philosophy

ginapse-cf is built on three principles that every contribution should respect:

```
1. Agent decides what to save — not the system
   → No automatic capture, no compression pipelines, no background LLM calls
   → The agent already has the LLM — trust it

2. Adapters implement interfaces — core never changes for a new backend
   → Adding PostgreSQL support = new file, no changes to ginapse.ts
   → The ports-and-adapters pattern is non-negotiable

3. Ship something that works first, optimize second
   → Phase 1 flat embeddings work fine
   → Phase 3 multilevel embeddings are better but optional
   → Never block a working feature waiting for a perfect one
```

---

## Repository structure

```
ginapse-cf/
├── src/
│   ├── core/               ← business logic (no infrastructure deps)
│   │   ├── ginapse.ts       ← 23 MCP tools — primary contribution target
│   │   ├── types.ts        ← add new types here first
│   │   ├── interfaces.ts   ← add new interface methods here
│   │   ├── saliency.ts     ← saliency engine
│   │   ├── deduplication.ts← semantic dedup
│   │   ├── working-memory.ts ← IWorkingMemory interface
│   │   ├── privacy.ts      ← tag stripping
│   │   ├── utils.ts        ← shared helpers
│   │   └── hybrid/
│   │       └── index.ts    ← hybrid v4 retrieval
│   │
│   ├── adapters/           ← infrastructure implementations
│   │   ├── cloudflare/     ← D1, Vectorize, Workers AI, DurableObject
│   │   ├── local/          ← SQLite, LanceDB, Ollama, InMemory
│   │   └── self-hosted/    ← ClickHouse, ScyllaDB, Postgres, Qdrant, TEI, Redis
│   │
│   ├── mcp/                ← MCP protocol layer
│   │   ├── server.ts       ← tool dispatch
│   │   └── tools.ts        ← Zod schemas for all tools
│   │
│   └── entrypoints/        ← deployment-specific startup
│       ├── local.ts        ← Node CLI + MCP stdio
│       ├── worker.ts       ← Cloudflare Worker
│       ├── clickhouse-tei.ts
│       └── hybrid-tei.ts
│
├── tests/                  ← always match src/ structure
├── migrations/             ← SQL schemas, one per backend
├── docker/                 ← docker-compose files
├── sdd/                    ← spec-driven development docs
└── SETUP.md                ← user-facing setup guide
```

---

## Getting started

```bash
git clone https://github.com/your-org/ginapse-cf
cd ginapse-cf
npm install

# Run tests to verify setup
npm run test

# Start local dev server
npm run serve

# Start MCP stdio (for agent testing)
npm run mcp
```

---

## Contribution types

### Type 1: New adapter

The most common contribution. Adds support for a new storage or embedding backend.

**Checklist:**
```
□ Implement IStore and/or IVectorStore and/or IEmbedder
□ Handle all v0.2 fields (saliency, pinned, evidence_count, etc.)
□ Coerce booleans (pinned: 0/1 → true/false)
□ Use parameterized queries (no string interpolation)
□ Implement getWeak() with BOTH decay AND saliency gate
□ Implement reinforce() as atomic UPDATE (not SELECT then UPDATE)
□ Write adapter contract tests (see tests/sqlite-store.test.ts pattern)
□ Add migration file if needed
□ Create entrypoint file
□ Add npm script to package.json
□ Document in SETUP.md
```

**Required test coverage:**
```typescript
// Every adapter must pass these tests (copy from SDD-011):
- saves and retrieves saliency
- coerces pinned to boolean
- stats() returns pinned_count and avg_saliency
- getWeak() respects saliency gate
- reinforce() is atomic
- FTS search works
- findByHash() dedup works
- findByTopicKey() upsert works
```

**Example PR description:**
```
Add: TiDB adapter (IStore)

- Implements all 25 IStore methods
- MySQL-compatible SQL with parameterized queries
- FTS via FULLTEXT INDEX
- Coerces TINYINT(1) → boolean for pinned field
- All v0.2 fields included in save() and stats()

Testing:
- tests/tidb-store.test.ts (skipped without TIDB_URL)
- All adapter contract tests pass

Migration:
- migrations/001_init_tidb.sql

Entrypoint:
- src/entrypoints/tidb.ts

Docs:
- SETUP.md: added TiDB section
```

---

### Type 2: New MCP tool

Adding a tool requires changes in 3 places:

**Step 1: Define the Zod schema in `src/mcp/tools.ts`**

```typescript
// Add to TOOL_REGISTRY:
my_new_tool: {
  description: "Clear, actionable description. What it does and when to use it.",
  schema: z.object({
    required_field: z.string().min(1).describe("What this field is for"),
    optional_field: z.number().optional().describe("Optional, default behavior if omitted"),
  }),
},
```

**Step 2: Implement in `src/core/ginapse.ts`**

```typescript
// Add method to GinapseCore class:
async my_new_tool(input: MyNewToolInput): Promise<MyToolResult> {
  // Implementation
  // - Never call external LLMs
  // - Return immediately for writes (async embedding)
  // - Include saliency/pinned in search results if applicable
}
```

**Step 3: Wire dispatch in `src/mcp/server.ts`**

```typescript
// Add case to dispatch():
case "my_new_tool":
  return core.my_new_tool(a as any);
```

**Step 4: Update tool count test**

```typescript
// tests/mcp-tools.test.ts:
it("exports exactly 24 tools", () => {  // increment count
  expect(Object.keys(TOOL_REGISTRY).length).toBe(24);
});
```

**Step 5: Add tests**

```typescript
// tests/core.test.ts or new file:
describe("my_new_tool", () => {
  it("does the expected thing", async () => { /* */ });
  it("handles edge case", async () => { /* */ });
  it("validates input schema", async () => { /* */ });
});
```

**Step 6: Update docs**

- Add to SDD-008 API Reference
- Add to README.md MCP Tools table
- Update tool count in SDD-015 if version changes

---

### Type 3: IStore method additions

When adding methods to IStore (e.g. for v0.3 beliefs):

**Step 1: Add to `src/core/interfaces.ts`**

```typescript
interface IStore {
  // existing...

  // new method:
  myNewMethod(arg: string): Promise<Result>;
}
```

**Step 2: Implement in ALL stores** (or provide base stub)

```typescript
// Add to InMemoryStore (tests/helpers.ts) first — reference implementation
async myNewMethod(arg: string): Promise<Result> {
  // Clean, simple implementation
}

// Then add to:
// src/adapters/local/SQLiteStore.ts
// src/adapters/cloudflare/D1Store.ts
// src/adapters/self-hosted/ClickHouseStore.ts
// src/adapters/self-hosted/PostgresStore.ts
```

**Step 3: Add migration if schema changes**

```sql
-- migrations/004_my_feature.sql
ALTER TABLE observations ADD COLUMN IF NOT EXISTS my_field TEXT;
CREATE INDEX IF NOT EXISTS idx_my_field ON observations(my_field);
```

---

### Type 4: Bug fix

```
□ Add a failing test that reproduces the bug
□ Fix the bug
□ Verify test passes
□ Check other stores are affected (bug may exist in multiple adapters)
□ Add changelog entry
```

---

### Type 5: Documentation

```
□ SDD files: technical specs and design decisions
□ SETUP.md: user-facing operational guide
□ README.md: project overview and quick start
□ Inline comments: why, not what (the code shows what)
```

---

## Code style

### TypeScript conventions

```typescript
// ✅ Interfaces over classes for public APIs
interface IStore { ... }

// ✅ Async/await everywhere (no raw Promises)
async function save(obs: Observation): Promise<SaveResult> { ... }

// ✅ Explicit return types on public methods
async mem_save(input: MemSaveInput): Promise<SaveResult> { ... }

// ✅ Prefer const, avoid let
const now = Date.now();

// ✅ Descriptive names > short names
const daysSinceLastAccess = (Date.now() - obs.last_accessed) / 86_400_000;
// not: const d = (Date.now() - obs.la) / 86400000;

// ✅ Null coalescing for optional fields
const room = obs.room ?? null;

// ✅ Template literals for SQL (with parameterized values)
const sql = `SELECT * FROM observations WHERE project = ? LIMIT ${limit}`;

// ❌ Never use type assertions on untrusted input
const obs = data as Observation;  // bad
const obs = validateObs(data);    // good
```

### SQL conventions

```sql
-- ✅ Always use parameterized queries
SELECT * FROM observations WHERE id = ?  -- SQLite
SELECT * FROM observations WHERE id = $1 -- PostgreSQL

-- ✅ Always filter soft-deleted
WHERE deleted_at IS NULL                  -- SQLite/PG
WHERE deleted_at = 0                      -- ClickHouse

-- ✅ Include archived check in user-facing queries
WHERE deleted_at IS NULL AND archived_at IS NULL

-- ✅ Order explicitly
ORDER BY created_at DESC LIMIT 20

-- ❌ Never trust user input in SQL strings
WHERE project = '${project}'  -- SQL injection risk
```

### Privacy conventions

```typescript
// ✅ Always strip private tags before embedding
const safeContent = stripPrivate(obs.content);

// ✅ Never embed prompt_context
// Bad: this.embedder.embed({ ...obs })  -- includes prompt_context
// Good:
const safeObs = {
  ...obs,
  content:        stripPrivate(obs.content),
  verbatim:       obs.verbatim ? stripPrivate(obs.verbatim) : null,
  prompt_context: null,  // NEVER embed this
};
const embeddings = await this.embedder.embed(safeObs);

// ✅ Check privacy before sync
if (isLocalOnly(obs.privacy)) continue;  // skip in exportChunk
```

---

## Testing conventions

### Test file naming

```
tests/core.test.ts          ← GinapseCore tool tests
tests/v0.2.test.ts          ← feature tests for a version
tests/sqlite-store.test.ts  ← adapter-specific tests
tests/helpers.ts            ← shared test utilities (no tests here)
tests/integration/          ← integration tests (skipped without env)
```

### Test structure

```typescript
describe("Component/Feature", () => {
  // Setup
  let core: GinapseCore;
  beforeEach(() => {
    const { core: c } = buildTestCore();
    core = c;
  });

  // Happy path
  it("does the expected thing", async () => {
    const result = await core.mem_save(makeObsInput({ title: "Test" }));
    expect(result.status).toBe("saved");
    expect(result.id).toBeTruthy();
  });

  // Edge cases
  it("handles empty input gracefully", async () => { /* */ });
  it("handles concurrent calls without corruption", async () => { /* */ });

  // v0.2 specific
  it("includes saliency in result", async () => {
    const result = await core.mem_save(makeObsInput({ type: "architecture" }));
    expect(result.saliency).toBeDefined();
    expect(result.saliency).toBeGreaterThan(0);
  });
});
```

### Helpers usage

```typescript
// Always use makeObs() for full Observation objects (v0.2 fields included)
import { makeObs, makeObsInput, buildTestCore } from "./helpers.ts";

// makeObsInput() — minimal input for mem_save()
const input = makeObsInput({ title: "My test", type: "bugfix" });

// makeObs() — full Observation with all v0.2 fields
const obs = makeObs({ id: "obs-1", saliency: 0.8, pinned: true });

// buildTestCore() — returns core + adapters for testing
const { core, store, vectors, embedder, scheduler } = buildTestCore();
```

---

## Pull request checklist

```
□ All tests pass: npm run test
□ TypeScript compiles: npm run typecheck
□ New code has tests
□ v0.2 fields included if touching observations
□ pinned coerced to boolean in adapters
□ getWeak() uses saliency gate (not just decay)
□ Private tags stripped before embedding
□ Parameterized SQL queries (no string interpolation)
□ SETUP.md updated if new deployment option
□ SDD updated if new architecture decision
□ README.md tool count updated if new MCP tool
□ Migration file created if schema changes
```

---

## SDD contribution guide

When adding or modifying SDDs:

### When to create a new SDD

- New major feature (warrant their own spec)
- Cross-cutting concern (affects multiple components)
- Design decision that needs justification
- External reference (how we use a third-party system)

### SDD structure template

```markdown
# SDD-XXX — Title

**Scope:** [versions affected]
**Theme:** [one-line description]
**Status:** [⬜ Planned / 🔄 In progress / ✅ Complete]
**Estimated effort:** [Small/Medium/Large/XL]

---

## Problem this solves
[Why does this SDD exist?]

## Spec
[The actual specification]

## Implementation
[How to implement it]

## Tests
[How to verify it works]

## Pending tasks
[Numbered task list with priorities]
```

### SDD numbering

```
SDD-000 to SDD-009: Core architecture
SDD-010 to SDD-019: Feature specs
SDD-020 to SDD-029: Operational guides
SDD-030+: Version-specific implementation details
```

---

## Release process

See SDD-020 for the full release process.

Quick summary:
```bash
# 1. All v0.X tasks in SDD-015 marked done
# 2. All tests pass
# 3. SETUP.md updated
# 4. README.md version bump
# 5. Tag release
git tag v0.2.0
git push origin v0.2.0
```

---

## Getting help

- **Architecture questions:** Read SDD-000 (overview) and SDD-009 (data model)
- **API questions:** Read SDD-008 (API reference)
- **Adapter questions:** Read SDD-011 (adapter guide)
- **Test questions:** Read SDD-006 (testing strategy)
- **New feature:** Create a new SDD before implementing

---

## Git workflow

### Fork y setup inicial

```bash
# 1. Fork en GitHub (botón "Fork")
# 2. Clonar tu fork
git clone https://github.com/TU_USUARIO/ginapse-cf
cd ginapse-cf

# 3. Añadir upstream (repo original)
git remote add upstream https://github.com/your-org/ginapse-cf

# 4. Verificar remotes
git remote -v
# origin   https://github.com/TU_USUARIO/ginapse-cf (fetch/push)
# upstream https://github.com/your-org/ginapse-cf   (fetch/push)

# 5. Instalar dependencias
npm install
```

### Branch naming conventions

```
feat/descripcion-corta          → nueva funcionalidad
fix/descripcion-del-bug         → corrección de bug
docs/que-documentas             → documentación únicamente
test/que-testeas                → añadir o mejorar tests
refactor/que-refactorizas       → refactoring sin cambio de comportamiento
perf/que-optimizas              → optimización de rendimiento
chore/tarea-mantenimiento       → dependencias, CI, build

Ejemplos reales:
  feat/openai-embedder
  feat/cohere-multilingual-embedder
  fix/sqlite-pinned-boolean-coerce
  fix/d1-store-missing-v0.2-fields
  docs/setup-tidb-section
  test/adapter-contract-suite
  perf/batch-scheduler-concurrent-embed
  chore/update-clickhouse-24
```

### Crear una branch

```bash
# Siempre partir de main actualizado
git fetch upstream
git checkout main
git merge upstream/main
git checkout -b feat/mi-nueva-funcionalidad
```

### Commit mientras trabajas

```bash
# Añadir cambios de forma granular
git add src/adapters/self-hosted/MyStore.ts
git add tests/my-store.test.ts
git commit -m "feat(adapters): add MyStore IStore implementation"

git add migrations/001_init_mystore.sql
git commit -m "feat(migrations): add MyStore initial schema"

git add docs/SETUP.md
git commit -m "docs(setup): add MyStore deployment section"
```

### Antes de abrir PR

```bash
# Sincronizar con upstream
git fetch upstream
git rebase upstream/main  # (o merge si prefieres)

# Resolver conflictos si los hay, luego:
git rebase --continue

# Verificar todo
npm run test
npm run typecheck

# Push de la branch
git push origin feat/mi-nueva-funcionalidad
```

---

## Formato de commits (Conventional Commits)

Seguimos la especificación [Conventional Commits](https://www.conventionalcommits.org/).

### Estructura

```
<tipo>(<scope>): <descripción corta>

[cuerpo opcional — explica el por qué, no el qué]

[footer opcional — refs issues, breaking changes]
```

### Tipos permitidos

| Tipo | Cuándo usarlo |
|---|---|
| `feat` | Nueva funcionalidad visible al usuario |
| `fix` | Corrección de bug |
| `docs` | Solo cambios en documentación |
| `test` | Añadir o corregir tests |
| `refactor` | Refactoring (sin nuevo comportamiento ni bug fix) |
| `perf` | Optimización de rendimiento |
| `chore` | Mantenimiento: deps, CI, build, scripts |
| `style` | Formato, espacios, punto y coma (sin cambio de lógica) |
| `revert` | Revertir un commit anterior |

### Scopes recomendados

```
core        → src/core/ (ginapse.ts, saliency.ts, etc.)
adapters    → src/adapters/ (cualquier adapter)
mcp         → src/mcp/ (tools.ts, server.ts)
entrypoints → src/entrypoints/
migrations  → migrations/
tests       → tests/
docker      → docker/
ci          → .github/workflows/
sdd         → sdd/
deps        → dependencias de npm
```

### Ejemplos correctos

```bash
# Funcionalidad nueva
git commit -m "feat(adapters): add CohereEmbedder for multilingual content"

git commit -m "feat(core): add mem_pin tool for permanent memory protection

Pinned observations are immune to the decay job regardless of
how low their strength or saliency gets.

Closes #45"

# Bug fix
git commit -m "fix(adapters): coerce SQLite pinned INTEGER to boolean in getById"

git commit -m "fix(core): getWeak() was archiving high-saliency memories

The v0.2 archiving rule requires BOTH low decay AND low saliency.
Previously only decay was checked, causing important architecture
observations to be archived prematurely."

# Breaking change
git commit -m "feat(core)!: change mem_save return type to include dedup metadata

BREAKING CHANGE: SaveResult now includes optional dedup field.
Callers checking status==='saved' are unaffected.
Callers checking exact object shape may need updates."

# Documentación
git commit -m "docs(sdd): complete SDD-011 adapter guide with IWorkingMemory spec"

# Chore
git commit -m "chore(deps): update clickhouse-server to 24-alpine"
```

### Ejemplos incorrectos

```bash
# ❌ Sin tipo
git commit -m "add cohere embedder"

# ❌ Demasiado vago
git commit -m "fix stuff"

# ❌ En pasado (usar imperativo)
git commit -m "feat: added CohereEmbedder"  # mal: "added"
git commit -m "feat: add CohereEmbedder"    # bien: "add"

# ❌ Primera letra mayúscula (usar minúsculas)
git commit -m "feat: Add CohereEmbedder"    # mal
git commit -m "feat: add CohereEmbedder"    # bien

# ❌ Punto final
git commit -m "fix: coerce pinned to boolean."  # mal: el punto
git commit -m "fix: coerce pinned to boolean"   # bien
```

---

## PR template

Crear en `.github/pull_request_template.md`:

```markdown
## Descripción

<!-- Qué hace esta PR y por qué es necesaria -->

## Tipo de cambio

- [ ] Nueva funcionalidad (`feat`)
- [ ] Corrección de bug (`fix`)
- [ ] Optimización de rendimiento (`perf`)
- [ ] Refactoring (`refactor`)
- [ ] Documentación (`docs`)
- [ ] Tests (`test`)
- [ ] Mantenimiento (`chore`)

## SDD relacionado

<!-- Qué SDD especifica esta implementación, si aplica -->
SDD: #___

## Cambios en la API

- [ ] Ninguno — cambios internos únicamente
- [ ] Nueva herramienta MCP (actualizar tool count en mcp-tools.test.ts)
- [ ] Nuevo campo en Observation (incluir migración + v0.2 fields)
- [ ] Nueva interfaz o métodos en IStore/IVectorStore/IEmbedder
- [ ] Cambio breaking (documentar en CHANGELOG)

## Checklist

### Obligatorio
- [ ] `npm run test` — todos los tests pasan
- [ ] `npm run typecheck` — sin errores TypeScript
- [ ] La PR tiene tests para el código nuevo

### Si toca observaciones / stores
- [ ] Todos los campos v0.2 incluidos en `save()` (saliency, pinned, evidence_count...)
- [ ] `pinned` se coerce a `boolean` en `getById()` (no retorna 0/1)
- [ ] `getWeak()` usa la saliency gate (no solo decay)
- [ ] `reinforce()` es un UPDATE atómico (no SELECT + UPDATE)
- [ ] SQL usa queries parametrizadas (sin interpolación de strings)

### Si toca privacidad / embeddings
- [ ] `stripPrivate()` llamado antes de embedding
- [ ] `prompt_context` excluido del embedding
- [ ] Obs con `privacy=local` excluidas del sync

### Si añade nueva funcionalidad
- [ ] SDD actualizado o nuevo SDD creado
- [ ] `SETUP.md` actualizado si hay nuevo modo de deployment
- [ ] `README.md` actualizado si hay nueva herramienta MCP
- [ ] `CHANGELOG.md` entrada añadida

### Si es breaking change
- [ ] Marcado como `feat!:` o `fix!:` en el commit
- [ ] BREAKING CHANGE en el footer del commit
- [ ] CHANGELOG documenta el impacto y cómo migrar

## Testing manual realizado

<!-- Describe qué has probado manualmente -->

```bash
# Comandos ejecutados para verificar el funcionamiento:
```

## Screenshots / output relevante

<!-- Si aplica (logs, resultados de benchmark, etc.) -->
```

---

## Code review process

### Para el autor

```
Antes de pedir review:
  □ Auto-review leyendo el diff completo
  □ Confirmar que los tests de CI pasan
  □ Añadir comentarios en el código donde la lógica no sea obvia
  □ Responder proactivamente las preguntas obvias en la descripción
  □ Marcar como "Draft" si aún no está lista para review
```

### Para el reviewer

**Qué revisar (por orden de importancia):**

```
1. CORRECCIÓN
   ¿El código hace lo que dice que hace?
   ¿Hay edge cases no cubiertos?
   ¿Los tests realmente verifican el comportamiento?

2. SEGURIDAD / PRIVACIDAD
   ¿Se llama stripPrivate() antes de embedding?
   ¿Hay SQL injection posible?
   ¿Se filtran obs con privacy=local en sync?

3. CONTRATOS DE INTERFAZ
   ¿Se implementan todos los métodos de IStore/IVectorStore?
   ¿Los campos v0.2 están en save() y stats()?
   ¿pinned se coerce a boolean?

4. RENDIMIENTO
   ¿reinforce() es atómico (no SELECT+UPDATE)?
   ¿getWeak() usa saliency gate?
   ¿Hay N+1 queries ocultos?

5. TESTS
   ¿Los tests son deterministas? (sin sleeps, sin timestamps fijos)
   ¿Se testean los edge cases?
   ¿Los tests de adapters usan el contrato compartido (SDD-011)?

6. DOCUMENTACIÓN
   ¿SDD actualizado si hay decisión de arquitectura?
   ¿SETUP.md actualizado si hay nuevo modo de deployment?
```

**Cómo dar feedback:**

```
✅ Aprobación: cambios correctos, listos para merge
⚠️ Comentario: sugerencia de mejora (no bloquea)
❌ Request changes: problema que debe resolverse antes del merge

Formato de comentario:
  [nit] pequeño detalle de estilo (el autor decide)
  [question] duda — puede ser información, no necesariamente un problema
  [suggestion] mejora opcional
  [blocker] debe resolverse antes del merge

Ejemplo:
  [nit] Preferible usar ?? en lugar de || aquí para evitar falsy coercion
  [blocker] getWeak() no está chequeando la saliency gate — archivará memorias importantes
  [question] ¿Por qué se usa REPLACE INTO en lugar de INSERT OR REPLACE?
```

---

## Issue reporting

### Bug report

Usar la plantilla de GitHub Issues:

```markdown
**Versión:** v0.2.0
**Stack:** Local / ClickHouse+TEI / CF Workers

**Descripción del bug**
[Qué ocurre vs qué debería ocurrir]

**Pasos para reproducir**
1. Arrancar con `npm run serve`
2. Llamar a `mem_save` con type="architecture"
3. Ejecutar decay job con `npm run decay`
4. Observar que la memoria se archiva aunque tiene saliency=0.9

**Logs relevantes**
```
[decay] archived: obs-abc123 "JWT auth decision" strength=0.08 saliency=0.90
```

**Comportamiento esperado**
La memoria NO debería archivarse porque saliency > 0.3 (la saliency gate).

**Entorno**
- OS: macOS 14.5
- Node: v20.12
- SQLite: 3.45
```

### Feature request

```markdown
**Problema que resuelve**
[Qué situación no está bien cubierta actualmente]

**Solución propuesta**
[Cómo lo resolverías — puede ser general, no hace falta código]

**Alternativas consideradas**
[Otras formas de resolver el mismo problema]

**SDD relacionado**
[Si existe un SDD que lo mencione como pendiente]

**¿Estás dispuesto a implementarlo?**
- [ ] Sí, puedo abrir una PR
- [ ] No, pero puedo ayudar con el diseño
- [ ] Solo lo reporto
```

---

## Development environment con backends reales

Para desarrollar y testear adapters que requieren infraestructura real:

### Setup completo de dev con Docker

```bash
# Levantar todos los backends de desarrollo
docker compose -f docker/docker-compose.dev.yml up -d

# Verificar que arrancan
docker compose -f docker/docker-compose.dev.yml ps
```

### `docker/docker-compose.dev.yml` (a crear)

```yaml
# docker/docker-compose.dev.yml
# Solo para desarrollo — no para producción
# Usa credenciales triviales, sin persistencia, sin resource limits

services:
  clickhouse-dev:
    image: clickhouse/clickhouse-server:24-alpine
    ports: ["18123:8123"]
    environment:
      CLICKHOUSE_USER:     dev
      CLICKHOUSE_PASSWORD: dev
      CLICKHOUSE_DB:       ginapse_test
    tmpfs: [/var/lib/clickhouse]  # en RAM — sin persistencia entre reinicios

  scylla-dev:
    image: scylladb/scylla:5.4
    ports: ["19042:9042"]
    command: --smp 1 --memory 512M --developer-mode 1 --overprovisioned 1
    tmpfs: [/var/lib/scylla]

  redis-dev:
    image: valkey/valkey:7-alpine
    ports: ["16379:6379"]
    command: valkey-server --save ""

  postgres-dev:
    image: postgres:16-alpine
    ports: ["15432:5432"]
    environment:
      POSTGRES_USER:     dev
      POSTGRES_PASSWORD: dev
      POSTGRES_DB:       ginapse_test
    tmpfs: [/var/lib/postgresql/data]

  tei-dev:
    image: ghcr.io/huggingface/text-embeddings-inference:cpu-1.5
    ports: ["18080:80"]
    command:
      - --model-id
      - BAAI/bge-small-en-v1.5  # modelo pequeño para dev (60MB)
      - --max-batch-tokens
      - "2048"
    volumes: ["tei-dev-models:/data"]

volumes:
  tei-dev-models:
```

### Variables de entorno para tests de integración

```bash
# .env.test (no commitear — añadir a .gitignore)
CLICKHOUSE_URL=http://localhost:18123
CLICKHOUSE_DB=ginapse_test
CLICKHOUSE_USER=dev
CLICKHOUSE_PASSWORD=dev

DATABASE_URL=postgres://dev:dev@localhost:15432/ginapse_test
REDIS_URL=redis://localhost:16379
SCYLLA_CONTACT_POINTS=localhost:19042
SCYLLA_DC=datacenter1
SCYLLA_KEYSPACE=ginapse_test

TEI_URL=http://localhost:18080
OLLAMA_URL=http://localhost:11434

INTEGRATION_TESTS=true
```

### Ejecutar tests de integración

```bash
# Cargar variables de entorno y ejecutar
source .env.test && npm run test

# O específicamente para un adapter:
CLICKHOUSE_URL=http://localhost:18123 CLICKHOUSE_USER=dev CLICKHOUSE_PASSWORD=dev \
  npx vitest tests/clickhouse-store.test.ts

# Verificar conectividad antes de testear:
curl -u dev:dev http://localhost:18123/ping  # ClickHouse
redis-cli -p 16379 ping                      # Redis
psql postgres://dev:dev@localhost:15432/ginapse_test -c "SELECT 1"  # Postgres
```

---

## Tipos de contribución adicionales

### Type 6: Optimización de rendimiento

```
□ Medir ANTES: npm run bench o scripts/benchmark.js
□ Implementar la optimización
□ Medir DESPUÉS: demostrar mejora con números
□ Asegurar que no hay regresión de correctitud (tests pasan)
□ Documentar el tradeoff si existe (velocidad vs consistencia, etc.)
□ Añadir entrada en SDD-013 con los números reales medidos
```

**Ejemplo de descripción de PR:**

```
perf(adapters): batch ScyllaDB reinforce writes with 50ms window

Before: 100 concurrent agents → 100 individual Scylla writes/search
After:  100 concurrent agents → ~2 batch writes/search (50ms window)

Benchmark results (100 concurrent agents, MacBook M2):
  mem_search p95 before: 180ms
  mem_search p95 after:   95ms  (-47%)

No correctness regression: all tests pass.
Tradeoff: reinforce is eventually consistent (50ms delay).
  Acceptable because: spaced repetition doesn't require ms precision.
```

### Type 7: Implementación de versión (v0.3, v0.4, v0.5)

Para implementar features de versiones futuras especificadas en los SDDs:

```
□ Leer el SDD de la versión (SDD-002 para v0.3, etc.)
□ Crear issue en GitHub enlazando la tarea del SDD
□ Comentar en el issue antes de empezar (evitar trabajo duplicado)
□ Implementar en feature branch con prefijo de versión:
    feat/v0.3-consolidation-pipeline
    feat/v0.3-episode-reconstructor
□ Los tests deben cubrir los escenarios descritos en el SDD
□ Actualizar el SDD marcando las tareas como ✅
□ Actualizar SDD-015 (roadmap) con las tareas completadas
□ Actualizar README.md con la nueva versión y sus features
```

---

## Gestión de dependencias

### Cuándo añadir una nueva dependencia

```
✅ Añadir en dependencies (runtime):
  → La dep se usa en producción (adapters, core, entrypoints)
  → Alternativa: implementación propia sería > 200 líneas

✅ Añadir en devDependencies:
  → Solo para tests, build, o desarrollo

✅ Añadir en optionalDependencies:
  → La dep solo es necesaria para un adapter específico
  → El sistema funciona sin ella (adaptador no usa esa dep)
  → Ejemplo: cassandra-driver (solo ScyllaStore), ioredis (solo Redis)

❌ No añadir si:
  → Solo se usa en 1 función que se puede escribir en 10 líneas
  → Tiene dependencias transitivas problemáticas
  → No se mantiene activamente
  → No tiene tipos TypeScript (o los tipos son muy malos)
```

### Proceso para añadir una dependencia

```bash
# 1. Verificar tamaño y mantenimiento en bundlephobia.com o npmjs.com
# 2. Instalar
npm install mi-nueva-dep
npm install --save-dev mi-nueva-dep-dev
npm install --save-optional mi-dep-opcional

# 3. Verificar que no rompe nada
npm run test
npm run typecheck

# 4. Documentar en el PR por qué se necesita y qué alternativas se descartaron
```

### Dependencias opcionales: manejo en código

```typescript
// src/adapters/self-hosted/ScyllaStore.ts
// Importar dinámicamente para que sea opcional
async connect(): Promise<void> {
  let Client: any;
  try {
    ({ Client } = await import("cassandra-driver"));
  } catch {
    throw new Error(
      "cassandra-driver not installed. Run: npm install cassandra-driver\n" +
      "Or: npm install --save-optional cassandra-driver"
    );
  }
  this.client = new Client({ /* ... */ });
  await this.client.connect();
}
```

---

## Breaking changes process

### Identificar un breaking change

Un cambio es **breaking** si alguien que usa la versión actual necesita
modificar su código o configuración para usar la nueva versión.

```
Breaking en IStore:
  ❌ Eliminar un método de IStore
  ❌ Cambiar la firma de un método (nuevos params obligatorios)
  ❌ Cambiar el tipo de retorno de forma incompatible

Breaking en MCP tools:
  ❌ Eliminar una herramienta MCP
  ❌ Cambiar un campo requerido en el input
  ❌ Cambiar el significado de un campo existente

Breaking en DB schema:
  ❌ Eliminar una columna
  ❌ Cambiar el tipo de una columna
  ❌ Renombrar una tabla o columna

NO breaking:
  ✅ Añadir métodos opcionales a IStore
  ✅ Añadir herramientas MCP nuevas
  ✅ Añadir columnas con DEFAULT
  ✅ Añadir campos opcionales al input de herramientas
  ✅ Cambiar comportamiento interno sin cambiar la API
```

### Proceso para introducir un breaking change

```
1. Discutir en issue antes de implementar
   → ¿Es necesario? ¿Hay alternativa no-breaking?

2. Deprecar primero (en versión MINOR)
   → Marcar como @deprecated en tipos y docs
   → Emitir console.warn() cuando se usa
   → Documentar la alternativa

   /** @deprecated Use newMethod instead. Will be removed in v1.0 */
   async oldMethod(...): Promise<Result> {
     console.warn("[ginapse] oldMethod is deprecated. Use newMethod instead.");
     return this.newMethod(...);
   }

3. Eliminar en versión MAJOR
   → Incrementar MAJOR en semver
   → Documentar en CHANGELOG con guía de migración
   → Actualizar SETUP.md si hay pasos de migración

4. Commit format para breaking change:
   feat(core)!: remove deprecated oldMethod

   BREAKING CHANGE: oldMethod removed. Use newMethod instead.
   Migration: replace all calls to oldMethod() with newMethod()
   oldMethod was deprecated in v0.3.0.
```

---

## Cuándo un SDD está "completo"

Un SDD se considera completo cuando:

```
□ El problema que resuelve está claramente descrito
□ La especificación es suficientemente detallada para implementar sin preguntas
□ Los tipos/interfaces están definidos con tipos TypeScript
□ Los casos de error y edge cases están contemplados
□ Los tests requeridos están listados (aunque no implementados)
□ Las tareas pendientes tienen prioridad y columna Done
□ Las dependencias con otros SDDs están explícitas
□ Si es un adapter: tiene pitfalls documentados
□ Si es una feature: tiene ejemplos de uso del agente
```

**Un SDD NO necesita:**
```
✗ Código 100% implementado (puede ser pseudocódigo o sketches)
✗ Tests escritos (solo listados)
✗ Benchmarks medidos (solo targets)
✗ Validación externa (el equipo puede iterar sobre él)
```

**Señales de que un SDD necesita más trabajo:**
```
→ "¿Cómo debería funcionar X?" — no está en el SDD
→ Implementar requiere decisiones que el SDD no toma
→ La tabla de tareas no tiene columna "Done"
→ Las tareas no tienen prioridad
→ Faltan secciones obvias para el tipo de SDD
```

---

## Getting help (actualizado)

| Pregunta | Dónde buscar |
|---|---|
| Arquitectura general | SDD-000 (overview) |
| Estado del proyecto y tareas | SDD-015 (roadmap) |
| API de herramientas MCP | SDD-008 (API reference) |
| Cómo añadir un adapter | SDD-011 (adapter guide) |
| Estrategia de tests | SDD-006 (testing) |
| Rendimiento y benchmarks | SDD-013 (performance) |
| Seguridad y privacidad | SDD-014 (security) |
| Cómo hacer una release | SDD-020 (release process) |
| Preguntas frecuentes | SDD-019 (FAQ) |
| Nueva feature → crear SDD | SDD-018 (este archivo) |
| Bug sin SDD existente | Abrir issue en GitHub |

---

## First-time contributors guide

### Por dónde empezar

Si es tu primera contribución a ginapse-cf, empieza por estas tareas
(ordenadas de menor a mayor complejidad):

```
🟢 Muy fácil (< 1 hora)
  → TEST-001: mcp-tools.test.ts count → 23 (cambiar 1 número)
  → Cualquier corrección de documentación o typo
  → Añadir un ejemplo a SDD-019 FAQ

🟡 Fácil (1-4 horas)
  → OPT-003: TEI warmup on startup (añadir 3 líneas a clickhouse-tei.ts)
  → OPT-005: SQLite busy_timeout tuning (añadir 2 pragmas)
  → TEST-002: SQLiteStore v0.2 field tests (copiar patrón de tests existentes)
  → SEC-02: Redis password + localhost binding en compose

🟠 Medio (1-2 días)
  → ADP-009: FallbackEmbedder (spec completa en SDD-011)
  → OPT-001: Query embedding cache LRU (spec en SDD-013)
  → INFRA-002: Rich /health endpoint (spec en SDD-005)
  → TEST-006: MCP server dispatch tests (spec en SDD-006)

🔴 Complejo (varios días)
  → ADP-002: OpenAIEmbedder (spec en SDD-011)
  → 001-01: PostgresStore v0.2 fields (spec en SDD-001)
  → INFRA-04: Backup CLI (spec en SDD-005)
```

### Labels de GitHub a buscar

```
good first issue  → Issues marcados como aptos para primera contribución
help wanted       → El equipo necesita ayuda aquí
bug               → Bug confirmado, bien aislado
documentation     → Solo documentación, no código
adapter           → Nuevo adapter de storage/embedder
performance       → Optimización de rendimiento
```

### Antes de empezar a implementar

```
1. Comentar en el issue: "Me gustaría trabajar en esto"
   → Evita trabajo duplicado si alguien ya está en ello

2. Leer el SDD relacionado si existe
   → La spec está ahí — no hace falta preguntar cómo implementarlo

3. Para tareas medianas/complejas: compartir el plan antes de codificar
   → Abre una discusión en el issue con tu enfoque propuesto
   → Ahorra tiempo si el enfoque no es el correcto

4. Para tareas pequeñas: ir directamente al código
   → No es necesario pedir permiso para typos o tests fáciles
```

---

## IDE setup recomendado

### VSCode

**Extensiones recomendadas** (`.vscode/extensions.json`):

```json
{
  "recommendations": [
    "dbaeumer.vscode-eslint",
    "esbenp.prettier-vscode",
    "bradlc.vscode-tailwindcss",
    "ms-vscode.vscode-typescript-next",
    "vitest.explorer",
    "zxh404.vscode-proto3",
    "github.copilot",
    "qwtel.sqlite-viewer",
    "cweijan.vscode-database-client2"
  ]
}
```

**Settings** (`.vscode/settings.json`):

```json
{
  "editor.formatOnSave": true,
  "editor.defaultFormatter": "esbenp.prettier-vscode",
  "editor.tabSize": 2,
  "editor.insertSpaces": true,
  "typescript.preferences.importModuleSpecifier": "relative",
  "typescript.tsdk": "node_modules/typescript/lib",
  "vitest.enable": true,
  "vitest.commandLine": "npx vitest",
  "files.exclude": {
    "**/node_modules": true,
    "**/.DS_Store": true
  },
  "[typescript]": {
    "editor.defaultFormatter": "esbenp.prettier-vscode"
  },
  "[sql]": {
    "editor.defaultFormatter": "adpyke.codesnap"
  }
}
```

**Debug config** (`.vscode/launch.json`):

```json
{
  "version": "0.2.0",
  "configurations": [
    {
      "name": "Debug MCP server",
      "type": "node",
      "request": "launch",
      "program": "${workspaceFolder}/src/entrypoints/local.ts",
      "args": ["serve"],
      "runtimeArgs": ["--loader", "tsx"],
      "env": {
        "ENGRAM_DB_PATH": "${workspaceFolder}/.dev/ginapse.db"
      },
      "sourceMaps": true,
      "console": "integratedTerminal"
    },
    {
      "name": "Debug tests",
      "type": "node",
      "request": "launch",
      "program": "${workspaceFolder}/node_modules/vitest/vitest.mjs",
      "args": ["run", "--reporter=verbose"],
      "console": "integratedTerminal"
    }
  ]
}
```

### JetBrains (WebStorm / IntelliJ)

```
Plugins recomendados:
  → Database Tools (incluido en WebStorm)
  → .env files support
  → Prettier
  → Vitest Runner

Settings importantes:
  → Languages → TypeScript → Use TypeScript service
  → Editor → Code Style → TypeScript → Tab size: 2
  → Tools → Prettier → Run on save: ✅
```

---

## Linting y formato de código

### Configuración actual

```bash
# TypeScript strict mode — zero tolerancia a errores de tipo
npm run typecheck   # tsc --noEmit

# Tests (vitest)
npm run test
npm run test:watch  # modo watch para desarrollo
npm run test:coverage

# No hay ESLint configurado aún (pendiente añadir)
# No hay Prettier configurado aún (pendiente añadir)
```

### Configuración recomendada (a implementar)

**`tsconfig.json` — opciones strict relevantes:**

```json
{
  "compilerOptions": {
    "strict": true,
    "noUncheckedIndexedAccess": true,
    "exactOptionalPropertyTypes": true,
    "noImplicitReturns": true,
    "noFallthroughCasesInSwitch": true,
    "forceConsistentCasingInFileNames": true
  }
}
```

**`.prettierrc` — formato consistente:**

```json
{
  "semi": true,
  "singleQuote": false,
  "tabWidth": 2,
  "trailingComma": "all",
  "printWidth": 100,
  "bracketSpacing": true,
  "arrowParens": "avoid"
}
```

**`.eslintrc.json` — linting TypeScript:**

```json
{
  "extends": [
    "eslint:recommended",
    "plugin:@typescript-eslint/recommended-type-checked"
  ],
  "parser": "@typescript-eslint/parser",
  "parserOptions": {
    "project": "./tsconfig.json"
  },
  "rules": {
    "@typescript-eslint/no-explicit-any": "warn",
    "@typescript-eslint/no-unused-vars": ["error", { "argsIgnorePattern": "^_" }],
    "@typescript-eslint/explicit-function-return-type": "off",
    "no-console": ["warn", { "allow": ["error", "warn"] }],
    "prefer-const": "error"
  },
  "ignorePatterns": ["dist/", "node_modules/"]
}
```

### Reglas de formato que se aplican manualmente (sin Prettier)

Hasta que se configure Prettier, seguir estas reglas:

```typescript
// Indentación: 2 espacios (nunca tabs)
function example() {
  const x = 1;
  if (x > 0) {
    return x;
  }
}

// Imports: agrupar y ordenar
// 1. Node built-ins
import * as fs from "fs";
import * as path from "path";

// 2. Dependencias externas
import { z } from "zod";

// 3. Imports internos (relativos)
import type { IStore } from "../../core/interfaces.ts";
import { stripPrivate } from "../../core/privacy.ts";

// Espaciado: línea en blanco entre secciones lógicas
async function memSave(input: MemSaveInput): Promise<SaveResult> {
  // Sección 1: validación y sanitización
  const sanitized = stripPrivate(input.content);

  // Sección 2: dedup check
  const hash = await hashObservation(sanitized);
  const dupe = await store.findByHash(hash, input.project, since);
  if (dupe) return { id: dupe.id, status: "duplicate" };

  // Sección 3: persistencia
  await store.save(obs);
  return { id: obs.id, status: "saved" };
}
```

---

## Naming conventions

### Archivos

```
src/core/            → camelCase.ts (ginapse.ts, saliency.ts)
src/adapters/        → PascalCase.ts (SQLiteStore.ts, TEIEmbedder.ts)
src/entrypoints/     → kebab-case.ts (clickhouse-tei.ts, hybrid-tei.ts)
src/mcp/             → camelCase.ts (server.ts, tools.ts)
tests/               → kebab-case.test.ts (sqlite-store.test.ts, v0.2.test.ts)
migrations/          → NNN_descripcion.sql (001_init.sql, 003_v0.2.sql)
docker/              → docker-compose.descripcion.yml
```

### Funciones y métodos

```typescript
// Herramientas MCP: mem_snake_case (convención heredada de Ginapse)
async mem_save(input: MemSaveInput): Promise<SaveResult> {}
async mem_search(input: MemSearchInput): Promise<CompactResult[]> {}

// Helpers internos: _prefijo para privados
private async _detectRelations(obs: Observation): Promise<void> {}
private async _refreshSaliency(id: string): Promise<void> {}

// Adapters: camelCase estándar
async save(obs: Observation): Promise<SaveResult> {}
async getById(id: string): Promise<Observation | null> {}
async findByHash(hash: string, project: string, since: number): Promise<Observation | null> {}

// Helpers de utilidad: camelCase descriptivo
function buildExcerpt(content: string, maxChars: number): string {}
function buildRoom(topicKey: string | null): string | null {}
function generateId(): string {}
```

### Variables y constantes

```typescript
// Constantes de módulo: SCREAMING_SNAKE_CASE
const ROLLING_WINDOW_MS = 60 * 60 * 1000;
const DEFAULT_WORKING_MEMORY_TTL = 30 * 60 * 1000;

// Variables locales: camelCase descriptivo
const daysSinceLastAccess = (Date.now() - obs.last_accessed) / 86_400_000;
const newStrength = Math.exp(-daysSinceLastAccess / stability);

// Booleanos: prefijo "is", "has", "should", "can"
const isArchivable = saliencyEngine.shouldArchive(obs, threshold);
const hasPinned    = stats.pinned_count > 0;
const isFallback   = embedder.modelId() === "fallback/none";

// Timestamps: sufijo "_at" o "_ms"
const createdAt    = Date.now();
const lastAccessMs = obs.last_accessed;
```

### Tipos e interfaces

```typescript
// Interfaces: prefijo "I" solo para interfaces de puerto (inyectables)
interface IStore      {} // sí — puerto de arquitectura
interface IEmbedder   {} // sí
interface IScheduler  {} // sí

// Tipos de dominio: PascalCase sin prefijo
type ObsType       = "bugfix" | "architecture" | ...;
type PrivacyLevel  = "public" | "local" | ...;
type RelationType  = "supersedes" | "contradicts" | ...;

// Inputs/Outputs de herramientas: sufijo Input/Result
interface MemSaveInput    {}
interface MemSearchInput  {}
interface SaveResult      {}
interface CompactResult   {}

// Configuración de adapters: sufijo Config
interface TEIConfig       {}
interface RedisConfig     {}
interface ClickHouseConfig {}
```

---

## Comandos útiles de vitest

```bash
# Ejecutar todos los tests
npm run test

# Solo un archivo
npx vitest tests/v0.2.test.ts

# Solo tests que coincidan con un patrón
npx vitest -t "mem_pin"           # tests cuyo nombre contiene "mem_pin"
npx vitest -t "SaliencyEngine"    # tests de SaliencyEngine

# Modo watch (re-ejecuta al guardar)
npm run test:watch
npx vitest tests/v0.2.test.ts --watch

# Con cobertura
npm run test:coverage
npx vitest --coverage tests/sqlite-store.test.ts

# Modo UI (browser)
npx vitest --ui

# Mostrar todos los tests incluso los que pasan
npx vitest --reporter=verbose

# Ejecutar solo tests de integración
INTEGRATION_TESTS=true npx vitest tests/integration/

# Saltar tests con .skipIf
# Los tests con describe.skipIf(SKIP) se saltan automáticamente
# para activarlos: set la variable de entorno correspondiente
CLICKHOUSE_URL=http://localhost:18123 npx vitest tests/clickhouse-store.test.ts
```

---

## Proceso de revisión de SDDs existentes

Los SDDs no son documentos inamovibles — evolucionan con el proyecto.

### Cuándo proponer cambios a un SDD

```
✅ La implementación reveló que la spec era incorrecta
✅ Una mejor solución existe que la especificada
✅ El SDD está incompleto y bloquea implementación
✅ Una decisión del SDD quedó obsoleta (dependencia deprecada, etc.)
✅ Se detectó un error técnico en la spec
```

### Proceso

```
1. Abrir issue en GitHub:
   "SDD-XXX: propuesta de cambio — [descripción breve]"

2. En el issue, explicar:
   → Qué dice el SDD actualmente
   → Por qué es incorrecto o incompleto
   → Qué propones en su lugar
   → Impacto en código que ya implementó la spec anterior

3. Discutir en el issue (al menos 48h si el cambio es significativo)

4. Si hay acuerdo: abrir PR con los cambios al SDD
   git commit -m "docs(sdd): update SDD-011 — fix CohereEmbedder input_type spec"

5. Si el cambio implica código ya implementado:
   → La PR del SDD debe incluir la corrección del código también
   → O crear un issue separado para el fix de código
```

### Tipos de cambios que NO necesitan issue

```
✅ Typos, gramática, formato
✅ Añadir ejemplos adicionales a spec existente
✅ Completar secciones claramente incompletas (tabla sin Done, sección vacía)
✅ Añadir nuevas tareas a la tabla de pendientes
```

---

## Maintainer responsibilities

### Quién es maintainer

Actualmente el proyecto es mantenido por el equipo core de ginapse-cf.
Para convertirse en maintainer:
- Mínimo 5 PRs mergeadas de calidad
- Buen historial de code reviews
- Comprensión de la arquitectura (ports-and-adapters, versioning)
- Disponibilidad para revisar PRs en 48-72h

### Qué hace un maintainer

```
Revisión de PRs:
  → Revisar en 48-72h hábiles (nunca dejar > 1 semana sin respuesta)
  → Si no puedes revisar: indicarlo en el PR ("@otro-maintainer podría revisar")
  → Mergear solo cuando CI pasa y al menos 1 review aprueba

Gestión de issues:
  → Etiquetar nuevos issues en 48h
  → Marcar "won't fix" con explicación si no se va a implementar
  → Assignar "good first issue" a tareas apropiadas

Releases:
  → Verificar que todas las tareas del SDD-015 están marcadas ✅
  → Ejecutar el proceso de SDD-020 paso a paso
  → Anunciar en changelog y comunicar a usuarios

SDDs:
  → Aprobar cambios a SDDs existentes
  → Crear nuevos SDDs para features importantes
  → Revisar que los SDDs estén completos antes de implementar
```

### Escalar un problema

```
Si un PR tiene conflicto de opiniones:
  → Pedir una segunda opinión de otro maintainer
  → Si persiste: crear un issue de decisión ("RFC: ...")
  → Votar con +1 / -1 en el issue (mayoría simple)

Si un issue requiere cambio de arquitectura:
  → Crear o actualizar un SDD
  → Discutir en el SDD antes de implementar
  → Nunca mergear cambios de arquitectura sin SDD

Si un bug es crítico (pérdida de datos, seguridad):
  → Hotfix inmediato (proceso en SDD-020)
  → No esperar al ciclo normal de PR review
  → Notificar a todos los maintainers
```

---

## Changelog format reference

Entradas del `CHANGELOG.md` siguiendo [Keep a Changelog](https://keepachangelog.com/):

### Estructura por versión

```markdown
## [0.3.0] — 2025-08-XX

### Added
- ConsolidationPipeline: forms Beliefs from groups of similar observations
- EpisodeReconstructor: temporal + graph expansion from a search anchor
- mem_beliefs tool: list active beliefs sorted by confidence
- mem_belief_get tool: full belief with supporting observations
- mem_consolidate tool: trigger manual consolidation for a project
- Session end now triggers async consolidation automatically
- migrations/004_v0.3.sql: safe upgrade from v0.2 (ADD COLUMN only)

### Changed
- mem_search now returns Episode when expand_episode=true (default)
- mem_session_end triggers async consolidation for the project

### Fixed
- PostgresStore: save() now includes all v0.2 fields
- D1Store: getWeak() now respects saliency gate (not just decay threshold)

### Migration
Run migrations/004_v0.3.sql on existing v0.2 databases:
\`\`\`bash
sqlite3 ~/.ginapse/ginapse.db < migrations/004_v0.3.sql
\`\`\`
```

### Cómo escribir cada sección

```
Added:
  → Una línea por feature/tool/adapter añadido
  → Empezar con el nombre del componente: "ConsolidationPipeline: ..."
  → Para herramientas MCP: "mem_XXX tool: descripción breve"

Changed:
  → Cambios de comportamiento existente (no breaking)
  → "mem_search now returns..." / "Session end now triggers..."

Fixed:
  → "ComponentName: descripción del fix"
  → Empezar con el componente afectado

Deprecated:
  → "method_name: deprecated, use new_method instead"
  → Indicar en qué versión se eliminará

Removed:
  → Solo en versiones MAJOR
  → "method_name removed (deprecated since v0.X.0)"
  → Incluir guía de migración

Security:
  → Descripción del problema + CVE si aplica
  → No revelar detalles de exploit antes de parchear

Migration:
  → Sección adicional (no estándar pero muy útil)
  → Comandos exactos para migrar desde la versión anterior
```

---

## Resumen: checklist completo de contribución

### Para cualquier PR

```
ANTES DE EMPEZAR:
  □ Leer el SDD relacionado si existe
  □ Comentar en el issue que vas a trabajar en ello
  □ Crear branch con naming correcto (feat/fix/docs/...)

DURANTE EL DESARROLLO:
  □ Commits atómicos con formato Conventional Commits
  □ Tests para todo código nuevo
  □ No commits de "WIP" — squash al final si es necesario

ANTES DE ABRIR LA PR:
  □ npm run test — todos pasan
  □ npm run typecheck — sin errores
  □ git rebase upstream/main — sin conflictos
  □ PR description completa (template rellenado)
  □ Self-review del diff completo

SI TOCA OBSERVACIONES/STORES:
  □ Todos los campos v0.2 en save()
  □ pinned coerce a boolean en getById()
  □ getWeak() usa saliency gate (no solo decay)
  □ reinforce() es UPDATE atómico
  □ SQL con queries parametrizadas

SI AÑADE NUEVA FUNCIONALIDAD:
  □ SDD actualizado o nuevo SDD creado
  □ SETUP.md si hay nuevo deployment
  □ README.md si hay nueva herramienta MCP
  □ CHANGELOG.md entrada
  □ SDD-015 roadmap actualizado

SI ES BREAKING CHANGE:
  □ Deprecar primero en versión anterior
  □ Commit con ! en el tipo: feat!:
  □ BREAKING CHANGE en el footer del commit
  □ Guía de migración en CHANGELOG

DESPUÉS DE MERGE:
  □ Cerrar el issue relacionado
  □ Marcar la tarea como ✅ en SDD-015
  □ Si completa una versión: iniciar proceso de release (SDD-020)
```

---

## Qué hacer cuando falla CI

### El CI tiene estas verificaciones en orden

```
1. npm ci              → instalación reproducible (falla si package-lock.json desincronizado)
2. npm run typecheck   → errores TypeScript
3. npm run test        → tests unitarios
4. npm run bench       → benchmark gate (solo en main)
```

### Errores comunes y cómo resolverlos

#### `npm ci` falla: package-lock.json desincronizado

```bash
# Error:
# npm ERR! cipm can only install packages when your package.json and
# package-lock.json are in sync

# Causa: hiciste npm install localmente y no commitiste el lockfile
# Fix:
npm install              # regenera package-lock.json
git add package-lock.json
git commit -m "chore(deps): sync package-lock.json"
git push
```

#### `typecheck` falla: error de tipo TypeScript

```bash
# Ver los errores detallados localmente:
npm run typecheck 2>&1 | head -50

# Error típico: campo v0.2 faltante en Observation
# src/adapters/self-hosted/MyStore.ts:45:5 - error TS2339:
#   Property 'saliency' does not exist on type 'Observation'
#
# Fix: añadir los campos v0.2 al save() y al tipo de retorno

# Error típico: método de IStore no implementado
# Class 'MyStore' incorrectly implements interface 'IStore'
# Property 'getWeak' is missing
#
# Fix: implementar todos los métodos de IStore (ver SDD-011)
```

#### Tests fallan: error de lógica

```bash
# Ver el test que falla con detalle:
npx vitest --reporter=verbose 2>&1 | grep -A 20 "FAIL\|✗"

# Error típico: pinned devuelve 0 en lugar de false
# Expected: false
# Received: 0
#
# Fix: añadir _coerce() en getById() y getAll():
private _coerce(row: any): Observation {
  return { ...row, pinned: row.pinned === 1 || row.pinned === true };
}

# Error típico: test no determinista (falla a veces)
# Expected: obs-123 to be first
# Received: obs-456 is first
#
# Causa: ORDER BY sin criterio estable cuando hay empates
# Fix: añadir columna desempate (created_at DESC, id ASC)
```

#### Tests fallan: timeout en tests de integración

```bash
# Error:
# Error: Timeout of 5000ms exceeded
#
# Causa 1: backend de integración no está levantado
docker compose -f docker/docker-compose.dev.yml ps
docker compose -f docker/docker-compose.dev.yml up -d
# Esperar 10-30s para ScyllaDB

# Causa 2: timeout demasiado corto para el backend
# Fix: aumentar timeout en el test específico:
it("conecta a ScyllaDB", async () => {
  // ...
}, 30_000);  // 30s timeout explícito
```

#### Benchmark gate falla (solo en main)

```bash
# Error:
# ❌ Performance regression detected
# mem_save p95: main=12ms PR=28ms (+133%)
#
# Causa: la PR introduce una operación lenta en el hot path
# Diagnóstico: perfilar localmente
node --prof src/entrypoints/local.ts serve &
# ejecutar operaciones...
node --prof-process isolate-*.log | head -50

# Fix habitual:
# 1. Mover la operación fuera del hot path (async scheduler)
# 2. Añadir caché si la operación es idempotente
# 3. Optimizar la query SQL (ver SDD-013)
```

---

## Resetear el entorno de desarrollo

```bash
# Resetear completamente la BD local
rm -f ~/.ginapse/ginapse.db
rm -rf ~/.ginapse/vectors/
rm -f /tmp/ginapse-test-*.db

# Resetear solo los vectores (mantener observaciones)
rm -rf ~/.ginapse/vectors/

# Resetear backends Docker de dev
docker compose -f docker/docker-compose.dev.yml down -v
docker compose -f docker/docker-compose.dev.yml up -d

# Resetear ClickHouse de dev (borrar todas las tablas)
curl -u dev:dev -X POST http://localhost:18123/ \
  --data "DROP DATABASE IF EXISTS ginapse_test"
curl -u dev:dev -X POST http://localhost:18123/ \
  --data "CREATE DATABASE ginapse_test"
# Re-aplicar schema:
curl -u dev:dev -X POST http://localhost:18123 \
  --data-binary @migrations/001_init_ch.sql

# Resetear ScyllaDB de dev
docker exec ginapse-scylla-dev cqlsh -e "DROP KEYSPACE IF EXISTS ginapse_test"
docker exec ginapse-scylla-dev cqlsh -f /migrations/001_init_scylla.cql

# Resetear Redis de dev
redis-cli -p 16379 FLUSHALL
```

---

## Aislamiento del entorno

### Nunca testear contra datos de producción

```bash
# ❌ NUNCA usar la DB de producción en tests
CLICKHOUSE_URL=http://prod-clickhouse:8123 npm run test  # PELIGROSO

# ✅ Siempre usar variables de entorno separadas
source .env.test  # apunta a backends de dev
npm run test

# ✅ O usar la InMemoryStore para tests unitarios (sin backends)
# → tests/helpers.ts ya lo hace: buildTestCore() usa InMemoryStore
```

### Separar datos de dev y producción en local

```bash
# La BD de producción está en ~/.ginapse/ginapse.db
# Para dev, usar una ruta diferente:

# Opción A: variable de entorno
ENGRAM_DB_PATH=/tmp/ginapse-dev.db npm run serve

# Opción B: directorio dedicado
mkdir -p ~/.ginapse-dev
ENGRAM_DB_PATH=~/.ginapse-dev/ginapse.db npm run serve

# Opción C: alias en .zshrc / .bashrc
alias ginapse-dev='ENGRAM_DB_PATH=/tmp/ginapse-dev.db'
ginapse-dev npm run serve
```

### Leer datos de producción de forma segura (read-only)

Si necesitas explorar datos reales para diagnosticar un bug:

```bash
# SQLite: abrir en modo read-only
sqlite3 -readonly ~/.ginapse/ginapse.db ".schema observations"
sqlite3 -readonly ~/.ginapse/ginapse.db \
  "SELECT title, type, strength, saliency FROM observations LIMIT 10"

# ClickHouse: usuario read-only (crear si no existe)
# En ClickHouse, crear usuario con permisos SELECT only:
# CREATE USER ginapse_reader IDENTIFIED WITH sha256_password BY 'read-only-pass';
# GRANT SELECT ON ginapse.* TO ginapse_reader;
CLICKHOUSE_USER=ginapse_reader CLICKHOUSE_PASSWORD=read-only-pass \
  node -e "
    const { ClickHouseStore } = require('./dist/adapters/self-hosted/ClickHouseStore.js');
    const store = new ClickHouseStore('http://prod:8123', 'ginapse', 'ginapse_reader', 'pass');
    store.stats().then(console.log);
  "

# D1 (Cloudflare): siempre es read-only desde wrangler
wrangler d1 execute ginapse \
  --command "SELECT COUNT(*) FROM observations" \
  --remote   # usa la D1 de producción (read-only query)
```

---

## Squash de commits antes de mergear

### Cuándo hacer squash

```
✅ Hacer squash:
  → La branch tiene commits de "WIP", "fix test", "oops"
  → Varios commits tocan el mismo archivo por el mismo motivo
  → Los commits no cuentan una historia coherente

✅ No hacer squash (mantener commits separados):
  → Cada commit es una unidad lógica independiente
  → Los commits tienen mensajes Conventional Commits correctos
  → La historia es legible tal como está
```

### Cómo hacer squash interactivo

```bash
# Squash de los últimos 4 commits:
git rebase -i HEAD~4

# Se abre el editor con:
# pick abc1234 feat(adapters): add MyStore skeleton
# pick def5678 fix: typo in MyStore
# pick ghi9012 test: add MyStore unit tests
# pick jkl3456 docs: update SETUP.md for MyStore

# Cambiar "pick" por "squash" (o "s") en todos menos el primero:
# pick abc1234 feat(adapters): add MyStore skeleton
# s    def5678 fix: typo in MyStore
# s    ghi9012 test: add MyStore unit tests
# s    jkl3456 docs: update SETUP.md for MyStore

# Al guardar, se abre otro editor para el mensaje final:
# Escribir el mensaje definitivo siguiendo Conventional Commits

# Push (necesita --force porque la historia cambió):
git push --force-with-lease origin feat/mi-adapter

# --force-with-lease es más seguro que --force:
# falla si alguien más pusheó a la branch mientras tanto
```

### Squash automático al mergear en GitHub

GitHub permite configurar el repositorio para hacer squash automático.
Si está activado, no es necesario hacer squash manual — GitHub lo hace al mergear.

```
Settings → General → Pull Requests:
  ✅ Allow squash merging
  ✅ Default commit message: Pull request title and description
  ☐ Allow merge commits  (desactivado — evita merge commits sucios)
  ☐ Allow rebase merging (desactivado — preferimos squash)
```

---

## Publicación de imágenes Docker

### Imágenes publicadas

ginapse-cf publica imágenes de contenedor en GitHub Container Registry (ghcr.io):

```
ghcr.io/your-org/ginapse-cf:latest      → última versión estable
ghcr.io/your-org/ginapse-cf:v0.2.0      → versión específica
ghcr.io/your-org/ginapse-cf:0.2         → minor version latest
ghcr.io/your-org/ginapse-cf:develop     → rama develop (pre-release)
```

### Cuándo se publican

```
Push a main:   → ghcr.io/...:develop
Release tag:   → ghcr.io/...:latest + ghcr.io/...:v0.X.Y + ghcr.io/...:0.X
PR:            → No se publica (solo CI)
```

### GitHub Actions para publicación (a implementar)

```yaml
# .github/workflows/publish.yml
name: Publish Docker image

on:
  push:
    branches: [main]
    tags: ["v*"]

jobs:
  publish:
    runs-on: ubuntu-latest
    permissions:
      contents: read
      packages: write

    steps:
      - uses: actions/checkout@v4

      - name: Login to GHCR
        uses: docker/login-action@v3
        with:
          registry: ghcr.io
          username: ${{ github.actor }}
          password: ${{ secrets.GITHUB_TOKEN }}

      - name: Extract metadata
        id: meta
        uses: docker/metadata-action@v5
        with:
          images: ghcr.io/${{ github.repository }}
          tags: |
            type=ref,event=branch
            type=semver,pattern={{version}}
            type=semver,pattern={{major}}.{{minor}}
            type=raw,value=latest,enable={{is_default_branch}}

      - name: Build and push
        uses: docker/build-push-action@v5
        with:
          context: .
          push: true
          tags: ${{ steps.meta.outputs.tags }}
          labels: ${{ steps.meta.outputs.labels }}
          cache-from: type=gha
          cache-to: type=gha,mode=max
```

### `Dockerfile` (a crear)

```dockerfile
# Dockerfile
FROM node:20-alpine AS base
WORKDIR /app
COPY package*.json ./
RUN npm ci --only=production

FROM base AS build
RUN npm ci
COPY . .
RUN npm run typecheck

FROM base AS runtime
COPY --from=build /app/src ./src
COPY --from=build /app/migrations ./migrations
COPY --from=build /app/tsconfig.json .

# Usuario no-root para seguridad
RUN addgroup -S ginapse && adduser -S ginapse -G ginapse
USER ginapse

EXPOSE 7437

# Healthcheck integrado
HEALTHCHECK --interval=10s --timeout=5s --start-period=30s \
  CMD wget --no-verbose --tries=1 --spider http://localhost:7437/health || exit 1

CMD ["npx", "tsx", "src/entrypoints/local.ts", "serve"]
```

---

## Índice de secciones (referencia rápida)

| Sección | Línea aprox. | Para quién |
|---|---|---|
| Philosophy | ~9 | Todos |
| Repository structure | ~30 | Nuevos contribuidores |
| Getting started | ~71 | Nuevos contribuidores |
| Contribution types 1-5 | ~90 | Implementadores |
| Contribution types 6-7 | ~1065 | Contribuidores avanzados |
| Code style | ~278 | Todos |
| Testing conventions | ~354 | Todos |
| PR checklist | ~415 | Antes de cada PR |
| SDD contribution guide | ~434 | Arquitectos / maintainers |
| Git workflow | ~511 | Nuevos contribuidores |
| Commit format | ~600 | Todos |
| PR template | ~700 | Referencia al abrir PR |
| Code review process | ~790 | Reviewers |
| Issue reporting | ~870 | Reporters de bugs |
| Dev environment | ~940 | Desarrolladores de adapters |
| Dependency management | ~1100 | Maintainers |
| Breaking changes | ~1160 | Maintainers |
| SDD complete definition | ~1225 | Arquitectos |
| First-time contributors | ~1260 | Primera contribución |
| IDE setup | ~1310 | Setup inicial |
| Linting y formato | ~1385 | Todos |
| Naming conventions | ~1445 | Todos |
| Vitest commands | ~1530 | Desarrolladores |
| SDD review process | ~1570 | Maintainers |
| Maintainer responsibilities | ~1615 | Maintainers |
| Changelog format | ~1680 | Maintainers |
| Complete checklist | ~1760 | Antes de cada PR |
| CI failures guide | ~1810 | Debugging |
| Resetear entorno | ~1860 | Debugging |
| Aislamiento entorno | ~1895 | Seguridad |
| Squash de commits | ~1930 | Git avanzado |
| Docker publishing | ~1975 | Maintainers |
