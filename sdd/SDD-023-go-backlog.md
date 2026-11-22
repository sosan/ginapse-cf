# SDD-023 — Backlog Go (`go/`): qué queda por implementar

Fecha: 2026-11-22. Estado base: tag `v0.7-go`, paridad **32/32** (ambos targets),
29/29 herramientas MCP, suite 11/11 paquetes, Fases 0–7 completas.
TS está congelado post-paridad; features nuevas son Go-only.

## 1. Paridad lograda (referencia, no trabajo pendiente)

- Contrato paridad: `pnpm parity check --target go --bin go/bin/ginapse` → 32/32.
- MCP: 29/29 tools (`go/internal/mcp/tools.go` ≡ `src/mcp/tools.ts`).
- Core: todos los módulos TS portados (mapeo de nombres: `graph-retrieval`→`graph.go`,
  `hierarchical`→`topology.go`, `relation-service`→`relations.go`, `saliency`/`deduplication`/
  `reranking`→dentro de `hybrid.go`/`saliency.go`/`dedup.go`, `privacy`→`util.go:StripPrivate`,
  `working-memory`→`internal/workingmem`, `project-pack`→`compact`/`export`).
- CLI: `search stats decay doctor compact sync navigate enrich eval decide version mcp serve`.
- Go-only ya hecho: `internal/eval` (Fase 6), `internal/decision` + `decide` (Fase 7),
  `go/scripts/start.sh`, `make release` (5 binarios estáticos en `dist/`).

## 2. Entrypoints TS sin equivalente Go (pendiente)

Go solo tiene SQLite + HNSW-in-SQLite (`internal/store`, `internal/vector/sqlitevec.go`).

| TS entrypoint | Estado Go | Trabajo |
|---|---|---|
| `self-hosted.ts` (Postgres + Qdrant) | ❌ no portado | Adapter `IStore` sobre Postgres + `IVectorStore` sobre Qdrant; entrypoint `ginapse serve --backend selfhosted` |
| `clickhouse.ts` (+`clickhouse-tei.ts`) | ❌ no portado | Adapter sobre ClickHouse (driver HTTP nativo); TEI vía Ollama |
| `hybrid.ts` (+`hybrid-tei.ts`) | ❌ no portado | ClickHouse (hot) + ScyllaDB (cold) vía puertos existentes |
| `worker.ts` / `mcp-do.ts` | ⛔ N/A por diseño | Cloudflare Workers + Durable Objects siguen en TS (wrangler); el binario Go no los reemplaza |
| `hono/` REST (23 rutas) | ⚠️ parcial | Go `internal/httpapi` expone 12 rutas `mem_*`; faltan ~11 (p.ej. `/mem/health`, `/mem/session/keep-alive`, `/observations/:id`, `/related/:id`, `/sync/manifest`, `/sessions/:id/end`, `/project`, `/context/:project`, `/doctor/:project`, `/timeline/:id`) |

## 3. Deuda técnica explícita

- `internal/core/lifecycle.go:63` — TODO: *relation decay pass* (el TODO también existe en TS; no es regresión).
- `internal/mcp/server.go:45` — `panic(err)` en arranque MCP; debería log + exit(1) limpio.
- Cobertura: `src/entrypoints/**` y adapters cloudflare excluidos por diseño; en Go los entrypoints CLI quedan cubiertos solo vía paridad, no tests unitarios directos.

## 4. Fase 7 — decision engine: integración pendiente (intencional)

Solo existe la superficie explícita `ginapse decide`. Los 5 puntos de integración del plan
**no** están cableados (guardarraíl: Jev nunca en critical path):

1. Clasificación de intent (sustituir regex de `intent.go`).
2. Re-ranking de candidatos del hybrid.
3. Detección de relaciones `mem_related`.
4. Decisiones consolidation/dedup (supersession/merge).
5. Clasificación type/privacy en ingest (`mem_save`).

Gate para promover Jev a default en cualquier flujo: comparativa medible R@k/P@k
con/sin gate usando `internal/eval` (harness ya existe). Hasta entonces: opt-in permanente.

## 5. Roadmap post-paridad sugerido (orden)

1. Completar REST hono faltante en `internal/httpapi` (barato, cierra superficie pública).
2. Fix `panic` en `mcp/server.go` + relation decay pass.
3. Adapter Postgres+Qdrant (`self-hosted`) — primero de los backends externos.
4. ClickHouse / hybrid (solo si hay despliegue self-hosted real que lo pida).
5. Integración del decision engine en 1–2 puntos (empezar por classify_ingest, el de
   menor riesgo) con gate de eval R@k/P@k antes de tocar re-ranking.

## 6. No es trabajo pendiente

- `worker.ts`, `mcp-do.ts`, wrangler deploy: permanecen en TS (Cloudflare es target TS).
- Migraciones compartidas `migrations/` y schema embebido: congelados (`make schema-check`).
- `GINAPSE_VECTORS=file` (FileStore legacy): soportado como fallback, no se extiende.
