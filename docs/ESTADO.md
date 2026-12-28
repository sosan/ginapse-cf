# Estado del proyecto (continuación) — 28 dic 2026

HEAD: `59d6c23` en `main`, working tree limpio, todo publicado en
`https://github.com/sosan/ginapse-cf`. README, `SETUP.md` y `docs/setup.md`
están al día.

---

## 1. Objetivo y conclusión general

Cerrar el gap de recuperación frente a **Engram** en LoCoMo
(R@50 0,9329 / MRR 0,5427 / R@1 0,4095 / R@200 0,9759, N=1536) y dotar al
backend embebido de un índice vectorial ANN.

**Conclusión del frente de recuperación**: agotadas las palancas baratas.
Nuestro sistema **encuentra la evidencia en la cola** (R@200 0,9817–0,9869 ≥
Engram) pero **no la ordena lo suficientemente arriba** (R@50 0,8017 alineado,
−13,12 pp; MRR 0,4518, −9,09 pts). El gap no se cierra con `w_fts`, rerank ni
re-encoding de episodios: exige cambiar **qué unidades de memoria se
construyen** (consolidación abstractive con LLM / grafo de entidades).

---

## 2. Resultados del bench (todos sobre `--samples 3`, N=494 o N=382)

| Experimento | N | R@1 | R@50 | R@200 | MRR | Estado |
|---|---|---|---|---|---|---|
| Baseline `w_fts=0.30` (CH 26.2, TEI f32) | 494 | 0,2935 | 0,8270 | 0,9767 | 0,4261 | — |
| **A `w_fts=0.45`** | 494 | 0,3502 | **0,8422** | 0,9821 | **0,4700** | **DEFAULT actual** (`f1cd143`) |
| B `A + rerank=1 top-200` | 494 | 0,3360 | 0,8239 | 0,9821 | 0,4549 | Descartado (empeora) |
| C1 episodios comprimidos a 1900 chars | 494 | 0,3421 | 0,8104 | 0,9796 | 0,4566 | Revertido (`1c3d05f`) |
| C2-lite vector de turnos finales en `vectors_room` | 494 | 0,3462 | 0,8175 | **0,9889** | 0,4521 | Revertido (`0b94402`) |
| C4 `--exclude-adversarial` (`w_fts=0.45`) | 382 | 0,3351 | 0,8017 | 0,9817 | 0,4518 | Flag añadido (`f0d3eb0`) |
| C4 barrida `w_fts=0.60` | 382 | 0,3403 | 0,7985 | 0,9808 | 0,4568 | — |
| C4 barrida `w_fts=0.75` | 382 | 0,3482 | 0,7894 | 0,9869 | 0,4591 | — |
| **Engram (referencia, cats 1–4)** | 1536 | 0,4095 | **0,9329** | 0,9759 | **0,5427** | — |

- N=1536 de Engram = **categorías 1–4 con evidencia**; la categoría 5 son 446
  preguntas adversariales (`adversarial_answer`) que nuestro bench incluía
  (y que eran más fáciles: al excluirlas R@50 *bajó* 4,05 pp).
- A/B 25.8 vs 26.2 con el mismo código Go (N=494): ΔR@50 −0,31 pts,
  eval +13,5 %. Los `text` indexes de 26.2 **nunca se consultaban**
  (`system.query_log`: 0 consultas con `hasAnyTokens`); retirados en `36cf7cb`.
- El índice invertido que sí se usa es `fts_postings` (BM25 Okapi en Go),
  consultado en **1 query `term IN (...)`** por búsqueda (`36cf7cb`).

---

## 3. Infraestructura: lecciones costosas (ya en `docs/setup.md`)

- **4 XML obligatorios de ClickHouse**, aplicar en **cada contenedor/host
  nuevo** (sección *«Configuración por defecto»* de `docs/setup.md`):
  `no-stderr-flood.xml`, `no-async-insert.xml`, `no-system-logs.xml`,
  `ginapse.xml`. Verificar siempre: `CH ok`, `async_insert=0`, y
  `system.tables ... '%log%'` → solo `error_log`, `text_log`.
- **`Code: 243 / Cannot reserve 1.00 MiB` con `df` libre**: venía de
  `SystemLog::flushImpl` (`part_log`/`metric_log`/`trace_log`) al agotarse
  reservas de `DiskLocal` tras `DROP DATABASE`/inserts fallidos. Solución:
  `no-system-logs.xml` + reiniciar CH; evitar `DROP DATABASE` entre variantes.
- **Bucle de `stderr.log` >20 GB** al llenarse el disco: cortado con
  `<console>false</console><size>100M</size><count>1</count>`.
- **Partes huérfanas en `/var/lib/clickhouse/store`**: limpiar con CH parado.
- **`/ping?user=...` devuelve 404 en 26.2**: usar
  `/?user=ginapse&password=changeme&query=SELECT%20version()`.
- **Sin systemd** (contenedores): `sudo service ... || sudo -u clickhouse ... --daemon`.
- **TEI nativo v1.7.4**: `cargo install --path router -F ort --locked`,
  `--port 8091 --prometheus-port 9001` (CH ocupa 9000); reranker en
  8092/9002 con `--huggingface-hub-cache` aparte.
- **`locomo10.json`**: descargar con `curl -fL` y validar
  `python3 -c "import json; ..."` (sin `-f` puede guardar HTML → `invalid character '<'`).

---

## 4. Frente DuckIR / chDB (donde estábamos)

- **`39cadbe` Fase 1**: migrado a `github.com/duckdb/duckdb-go/v2 v2.20001.0`
  (DuckDB **2.0.1**), mínimo para `duckir` (matriz 1.5.5/1.5.6, 2.0.0/2.0.1).
- **`c6367e0` Fase 2**: `GINAPSE_DUCKDB_DUCKIR=1` instala/carga la extensión
  `duckir` y crea `vectors_duckir` (`FLOAT[d]` fijo + `DUCKIR_VSS`
  `metric='cosine', quantization='u8'`); `Query` usa
  `ORDER BY array_cosine_distance(vec, ?::FLOAT[d]) ASC LIMIT ?`. Fallback
  graceful a `DOUBLE[]` + scan exacto si la extensión no carga.
- **`59d6c23`**: `chdb-tei` documentado como plan B (mismo `clickhouse.Store`,
  hereda `RankBM25` + `w_fts=0.45`, sin servidor CH, TEI 768 d).

**Pendiente (requiere host con AVX2; esta máquina de desarrollo es i3-3110M sin
AVX2 → `SIGILL` en los tests `-tags duckdb`)**:

1. `go build -tags duckdb -o ~/bench-262/ginapse-duckdb ./cmd/ginapse`
2. Ejecutar `GINAPSE_BACKEND=duckdb-tei GINAPSE_DUCKDB_DUCKIR=1
   DUCKDB_PATH=$PWD/locomo-duckir.duckdb ... --samples 3 --k 200
   --exclude-adversarial` (comando completo en `docs/setup.md` §«Backend DuckDB + DuckIR»).
   Confirmar en stderr `[ginapse-go] duckir activo: vectors_duckir (768d, cosine/u8)`.
3. Repetir sin `GINAPSE_DUCKDB_DUCKIR=1` (otro `DUCKDB_PATH`) como baseline
   DuckDB. Referencias: DuckDB sin ANN ~75,6 % R@50 (con adversariales);
   ClickHouse alineado **0,8017**; Engram **0,9329**.
4. Si `duckir` no carga: ejecutar `chdb-tei` (`docs/setup.md` §C.1) como plan B.
5. Si DuckIR funciona: **Fase 3** = activarlo por defecto en el backend DuckDB
   y evaluar `match_bm25` (ext `fts`) para la señal léxica.

---

## 5. Otras decisiones abiertas

- **Run N=1536 definitivo**: `./ginapse eval-locomo --data ./locomo10.json
  --samples 10 --k 200 --exclude-adversarial` (~2–3 h, `docs/setup.md`), para
  publicar el número alineado con Engram. No ejecutado todavía.
- **Rediseño de consolidación** (si se quiere atacar los 13 pp): memorias
  abstractive con LLM + grafo de entidades; C3 tal cual está bloqueado
  (`ConsolidationPipeline` guarda beliefs en tabla `beliefs`, que `HybridV4`
  no puntúa, y `FormBelief` re-embed 1451 turnos para exigir coseno ≥0,75).
- **Documentación**: `README.md` actualizado con arquitectura TS+Go y 33 MCP
  tools; eliminada la comparación con el proyecto desaparecido
  `Gentleman-Programming/ginapse`; `MOTORES-BUSQUEDA.md` y `docs/setup.md`
  recogen todos los resultados y comandos.

---

## 6. Cómo retomar

```bash
git pull origin main
# Revisar puntos de decisión en §4 y §5
# Comandos ejecutables: docs/setup.md (Docker §A, nativo §B, DuckIR, chDB §C)
# Resultados históricos: MOTORES-BUSQUEDA.md y docs/ESTADO.md (este archivo)
```
