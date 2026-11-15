# Suite de paridad TS ↔ Go (Fase 0)

Contrato ejecutable que mide si el futuro binario Go (`go/cmd/ginapse`) se
comporta **exactamente igual** que el servidor TypeScript actual. No se
compara contra una spec ideal, sino contra el comportamiento real —
bugs incluidos (ver "Hallazgos" al final).

## Comandos

```bash
# Regenerar la referencia (corre el pipeline DOS veces y rehúsa escribir
# si ambas corridas no son idénticas — detector de fugas de nondeterminismo)
pnpm parity export

# Verificar el TS contra la referencia
pnpm parity check --target ts                       # exit 0 = GREEN

# Verificar el Go (pre-Fase 1 → exit 2 = PENDING)
(cd go && make bin/ginapse)
pnpm parity check --target go --bin go/bin/ginapse
```

## Anatomía

| Fichero | Rol |
|---|---|
| `seed.ts` | Dataset determinista: 33 observaciones fijas (todos los `ObsType`, privacy tiers, decay, estados de higiene), 4 sesiones, 8 relaciones, 3 beliefs, 5 filas de log de búsqueda. Ids y epoch-ms fijados por construcción. |
| `stubs.ts` | Sustitutos deterministas de Ollama / LanceDB / scheduler — el "contrato de fixture" que Go tiene que replicar (algoritmo de vectores abajo). |
| `fixture-server.ts` | El mismo `createMcpServer` + `StdioMcpServer` de producción, wireado al dataset. |
| `cases.ts` | 32 casos `(tool, args)` en ORDEN contractual (writes → reads → admin). |
| `fixtures/expected.json` | La referencia canónica normalizada (commiteada). |
| `run-parity.ts` | Runner: export/check/diff, normalizador y detector de nondeterminismo. |

## Contrato que Go debe replicar

1. **Dataset idéntico** — `seed.ts` exercita `SQLiteStore` con SOLO
   `migrations/001_init.sql` (igual que `local.ts` en prod). El **Motor** en
   Go debe crear la DB con el mismo SQL de la misma migración y el mismo orden
   de inserts.
2. **Embedder determinista** (`stubs.ts`):
   - `k` = los 4 primeros bytes de `sha256(texto)` como uint32 big-endian.
   - Para `i` en `[0..63]`: `d = sha256("<k>:<i>")`; `a` = los 4 primeros
     bytes de `d` como uint32 BE; `v[i] = (a / 4294967296) * 2 - 1`.
   - Sin normalización. `embed(obs)` construye el mapa de 4 vectores con
     los mismos `buildRoot/Wing/Room/DrawerText` copiados textualmente de
     `src/adapters/local/OllamaEmbedder.ts`; `embedQuery(t) = stubVec(t)`.
   - `modelId() = "deterministic-stub@v1"`, `dimensions() = 64`.
3. **Vector store stub** — consulta = coseno sobre todos los inserts
   (fórmula exacta de `src/core/utils.ts::cosineSim`, incluido el
   `+1e-8`), orden por `score desc` y tie-break `id asc`, `topK` recorte.
4. **Scheduler** — mismo fire-and-forget con errores a stderr; el driver
   espera 30ms (o `quietMs` explícito) después de cada llamada para
   vaciar microtareas.
5. **Wire protocol** — respuestas del dispatch de `src/mcp/server.ts`:
   si Go implementa el mismo MCP, debe aplicar los mismos ajustes y
   producir resultados comparables de forma determinista.

## Reglas de normalización del diff

- UUIDs v4 (ids generados en ejecución) → tokens `@id01`, `@id02`… en
  orden de primer avistamiento **dentro de cada caso**.
- Enteros en `[1.5e12, 3e12]` (timestamps derivados de `Date.now()`,
  incluyendo el dataset sembrado) → `"@T"`.
- Claves cuyo nombre matchea `/duration|elapsed|took|latency/i` → `"@ms"`.
- Flotantes no enteros → redondeados a 1e-9 (tolerancia para diferencias
  de scheduling IEEE entre runtimes; ambos procesan exactamente las
  mismas operaciones aritméticas).
- Claves de objeto ordenadas (diff estructural, no de orden).

## Hallazgos de la Fase 0 (comportamiento TS real capturado)

1. **Bug P1 — `mem_search` rompe con Matches semánticas en local**: 
   `hybridV4` consulta FTS5 con query `"*"` (búsqueda temporal ± 7 días
   del anchor semántico). FTS5 rechaza el star-bare
   (`SqliteError: unknown special query:`). En SQLite local **todas** las
   `mem_search` devuelven `isError` en cuanto existan vectores indexados.
   No se corrige en Fase 0: los fixtures capturan el error y Go debe
   replicar el mismo comportamiento (si se corrige en TS, se re-exportan
   los fixtures y las dos implementaciones usan la misma verdad).
2. **Gap — v0.6 tools no despachadas**: `mem_export`,
   `mem_import`, `mem_link`, `mem_unlink`, `mem_relations`,
   `mem_graph_expand` están en el `TOOL_REGISTRY` con schemas, pero el
   `switch` de `server.ts` no los atiende → `Unhandled tool: …`. Los
   casos no los ejercitan: decisión consciente (fijar la verdad del
   estado actual). Cuando Go los implemente (Fase 5), esta brecha se
   resolverá por ese lado según el plan.
3. **Drift de schema local**: `local.ts` solo aplica `001_init.sql`, y el
   `INSERT` de `SQLiteStore` no incluye columnas v0.2+ (`saliency`,
   `pinned`, `evidence_count`, `merged_from`…), que por tanto nunca
   persisten en SQLite local. La vista `archivable_observations`
   referencia columnas que no existen en la tabla en modo local →
   `getWeak()` (decay CLI) fallaría en runtime; ningún tool MCP la
   llama, así que la suite no lo ejercita. Se decide: los fixtures
   capturan este comportamiento exactamente (el Go debe hacer lo
   mismo con solo-001).
4. **`mem_get_observation` ignora `detail`** en dispatch (pasa solo el
   `id`) — siempre devuelve la observación completa sin importar
   `detail` del schema. Capturado tal cual.
5. **`better-sqlite3` binding no estaba compilado** en un checkout limpio
   (pnpm ≥10 no ejecuta postinstall sin aprobación). Se resolvió por
   sesión descargando el prebuild a mano; la solución definitiva es
   declarar `pnpm.onlyBuiltDependencies: ["better-sqlite3", ...]` en
   `package.json` para que un `pnpm install` limpio compile todo.
6. **Determinismo del export**: la única fuga que el pipeline detectó fue
   `duration_ms` en los resultados de consolidación → normalizada
   ("@ms").

## Estado

- `check --target ts` → **32/32 PASS**
- `check --target go` → **32 PENDING (exit 2)** hasta Fase 1
