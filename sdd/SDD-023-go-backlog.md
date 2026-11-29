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

## 2. Entrypoints TS sin equivalente Go — PARCIAL (Fases 8–9 hechas)

| TS entrypoint | Estado Go | Notas |
|---|---|---|
| `self-hosted.ts` (Postgres + Qdrant) | ✅ `GINAPSE_BACKEND=selfhosted` | `internal/store/postgres.go` + `internal/vector/qdrant.go`; compose `docker/docker-compose.selfhosted.yml` (añadido — faltaba, era el drift) |
| `clickhouse.ts` / `clickhouse-tei.ts` | ✅ `GINAPSE_BACKEND=clickhouse[-tei]` | `internal/clickhouse` (Store+Vectors vía HTTP API); verificado contra CH 24 real (save/search/stats); TEI cubierto con httptest (descarga de modelo bloqueada en sandbox) |
| `hybrid.ts` (ClickHouse + ScyllaDB) | ❌ no portado | ScyllaStore (304 líneas TS) pendiente; comp compose `single-dc.yml` ya corregido (rutas de migraciones) |
| `worker.ts` / `mcp-do.ts` | ⛔ N/A por diseño | Cloudflare Workers + DO siguen en TS |
| `hono/` REST (23 rutas) | ⚠️ parcial | Go `internal/httpapi` expone 12 rutas `mem_*`; faltan ~11 |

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

1. ~~Backends externos~~ ✅ Fases 8–9: Postgres+Qdrant y ClickHouse(+TEI) hechos.
2. Completar REST hono faltante en `internal/httpapi` (barato, cierra superficie pública).
3. Fix `panic` en `mcp/server.go` + relation decay pass.
4. Hybrid ClickHouse+ScyllaDB (`single-dc.yml`) — solo si hay despliegue real que lo pida.
5. Integración del decision engine en 1–2 puntos (empezar por classify_ingest, el de
   menor riesgo) con gate de eval R@k/P@k antes de tocar re-ranking.

## 6. No es trabajo pendiente

- `worker.ts`, `mcp-do.ts`, wrangler deploy: permanecen en TS (Cloudflare es target TS).
- Migraciones compartidas `migrations/` y schema embebido: congelados (`make schema-check`).
- `GINAPSE_VECTORS=file` (FileStore legacy): soportado como fallback, no se extiende.
