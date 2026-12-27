# Setup: ClickHouse + TEI + ginapse-go (bench LoCoMo)

Guía reproducible para montar el stack del benchmark de memoria con **Docker** o **sin Docker (Linux nativo)**, y lanzar `ginapse eval-locomo`.

Versiones de referencia (mismas que el CI, `.github/workflows/bench-locomo.yml`):

| Componente | Versión |
|---|---|
| ClickHouse | `26.2` (`26.2.19.43`) |
| TEI | `v1.7.4` (imagen `cpu-1.7.4`), `BAAI/bge-base-en-v1.5`, 768 d |
| TEI rerank | `BAAI/bge-reranker-base` (opcional, puerto 8092) |
| Go | `1.26` |

El binario Go se compila con `cd go && go build -o ../ginapse ./cmd/ginapse` (sin tags; el backend `clickhouse-tei` usa HTTP y no necesita librerías nativas).

---

## Configuración por defecto de ClickHouse (obligatoria, Docker y nativo)

Estos cuatro ficheros se aplican **siempre**, en **cada contenedor / host nuevo**:
- `no-stderr-flood.xml` corta el bucle de logging que puede llenar `stderr.log`
  con >20 GB cuando el disco se agota.
- `no-async-insert.xml` evita `Code: 243 / WaitForAsyncInsert` al reservar 1 MiB
  (el cliente Go escribe `INSERT ... FORMAT JSONEachRow` síncrono).
- `no-system-logs.xml` desactiva los `system.*_log` (tablas MergeTree) cuyos
  hilos de fondo lanzan `Cannot reserve 1.00 MiB` al agotarse las reservas de
  `DiskLocal` tras `DROP DATABASE`/inserts fallidos, aunque `df` muestre libre.
- `ginapse.xml` define el usuario/DB del bench.

```bash
mkdir -p ~/bench-262/ch-config/{config.d,users.d}

cat > ~/bench-262/ch-config/config.d/no-stderr-flood.xml <<'XML'
<clickhouse>
  <logger>
    <level>warning</level>
    <console>false</console>
    <size>100M</size>
    <count>1</count>
  </logger>
</clickhouse>
XML

cat > ~/bench-262/ch-config/users.d/ginapse.xml <<'XML'
<clickhouse>
  <users>
    <ginapse>
      <password>changeme</password>
      <networks><ip>::/0</ip></networks>
      <profile>default</profile>
      <quota>default</quota>
      <access_management>1</access_management>
    </ginapse>
  </users>
</clickhouse>
XML

cat > ~/bench-262/ch-config/users.d/no-async-insert.xml <<'XML'
<clickhouse>
  <profiles>
    <default>
      <async_insert>0</async_insert>
    </default>
  </profiles>
</clickhouse>
XML

# Desactivar system.*_log (tablas MergeTree): sus hilos de fondo son los que
# lanzan 'Cannot reserve 1.00 MiB' cuando las reservas de DiskLocal se agotan
# tras DROP DATABASE / inserts fallidos, aunque df muestre 20 GB libres.
cat > ~/bench-262/ch-config/config.d/no-system-logs.xml <<'XML'
<clickhouse>
  <query_log remove="remove"/>
  <query_thread_log remove="remove"/>
  <query_metric_log remove="remove"/>
  <part_log remove="remove"/>
  <metric_log remove="remove"/>
  <asynchronous_metric_log remove="remove"/>
  <trace_log remove="remove"/>
  <processors_profile_log remove="remove"/>
</clickhouse>
XML
```

- **Docker**: se montan en el `docker run` de la sección A.1 (`:ro`).
- **Sin Docker** (o contenedor recién creado): copiar, **reiniciar CH** y verificar
  antes de lanzar cualquier bench:
  ```bash
  sudo cp ~/bench-262/ch-config/config.d/*.xml /etc/clickhouse-server/config.d/
  sudo cp ~/bench-262/ch-config/users.d/*.xml /etc/clickhouse-server/users.d/

  sudo service clickhouse-server stop
  sudo service clickhouse-server start || \
    sudo -u clickhouse /usr/bin/clickhouse-server --config-file=/etc/clickhouse-server/config.xml --daemon
  sleep 8

  curl -sf 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=SELECT%20version()' && echo " <- CH ok"
  clickhouse-client -q "SELECT value FROM system.settings WHERE name = 'async_insert'"   # debe ser 0
  clickhouse-client -q "SELECT name FROM system.tables WHERE database='system' AND name LIKE '%log%'"
  # debe mostrar solo: error_log, text_log
  ```
  Si `CH ok` no aparece, `async_insert` no es `0` o siguen apareciendo
  `part_log`/`metric_log`/`trace_log`, **no lances el bench** hasta aplicarlos.

---

## A) Con Docker (recomendado, paridad exacta con el CI)

### 1. Arrancar ClickHouse y TEI

```bash
mkdir -p ~/bench-262/tei-data
cd ~/bench-262

# Tags exactos del CI + configuración por defecto (el usuario ginapse ya existe
# en users.d, pero se mantienen las env vars por compatibilidad con el entrypoint)
docker run -d --name bench-ch-262 --restart no \
  -e CLICKHOUSE_DB=ginapse -e CLICKHOUSE_USER=ginapse \
  -e CLICKHOUSE_PASSWORD=changeme -e CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1 \
  -v "$PWD/ch-config/config.d:/etc/clickhouse-server/config.d:ro" \
  -v "$PWD/ch-config/users.d:/etc/clickhouse-server/users.d:ro" \
  -p 8123:8123 clickhouse/clickhouse-server:26.2

docker run -d --name bench-tei-174 --restart no \
  -e MODEL_ID=BAAI/bge-base-en-v1.5 \
  -v "$PWD/tei-data:/data" -p 8091:80 \
  ghcr.io/huggingface/text-embeddings-inference:cpu-1.7.4

# Esperar (1ª vez: ~50 s descarga modelo + ~100 s warmup)
until curl -sf http://127.0.0.1:8123/ping >/dev/null; do sleep 2; done
until curl -sf http://127.0.0.1:8091/health >/dev/null; do sleep 5; done
```

Alternativa más corta con `docker compose` (usa `26.2-alpine` y `cpu-1.7`, builds ligeramente distintos al CI):

```bash
docker compose -f docker/docker-compose.clickhouse-tei.yml up -d clickhouse tei
```

### 2. Compilar y descargar el dataset

```bash
cd /ruta/a/ginapse-cf/go
go build -o ~/bench-262/ginapse ./cmd/ginapse
curl -sL -o ~/bench-262/locomo10.json \
  https://raw.githubusercontent.com/snap-research/locomo/main/data/locomo10.json
```

### 3. Lanzar el benchmark

```bash
cd ~/bench-262
GINAPSE_BACKEND=clickhouse-tei CLICKHOUSE_URL=http://localhost:8123 \
CLICKHOUSE_DB=ginapse CLICKHOUSE_USER=ginapse CLICKHOUSE_PASSWORD=changeme \
TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
CLICKHOUSE_VECTOR_DIMS=768 CLICKHOUSE_NO_ANN=1 GINAPSE_SCHED=inline \
./ginapse eval-locomo --data ./locomo10.json --samples 3 --k 200 \
  2> ./locomo-stderr.log | tee ./locomo-report.json
```

- `--samples 3` = 494 casos, ~25–30 min en 4 vCPU modernas (comparable con los baselines del CI).
- `--samples 10` = 1977 casos, ~2 h; **sin límite de 90 min** del workflow de GitHub Actions.
- `locomo-report.json`: métricas R@1 / R@50 / R@200 / MRR / P@50.
- `locomo-stderr.log`: timings por fase (`[locomo] ingest ...`, `[locomo] eval ...`) y `[locomo] cola TEI drenada`.

### 4. Reranker opcional (cross-encoder, +5,2 pp R@50 en CI)

```bash
docker run -d --name bench-tei-rerank --restart no \
  -e MODEL_ID=BAAI/bge-reranker-base -v "$PWD/tei-data:/data" -p 8092:80 \
  ghcr.io/huggingface/text-embeddings-inference:cpu-1.7.4
until curl -sf http://127.0.0.1:8092/health >/dev/null; do sleep 5; done
```

Añadir al comando del bench:

```bash
GINAPSE_W_FTS=0.45 GINAPSE_RERANK=1 GINAPSE_RERANK_TOPN=200 \
TEI_RERANK_URL=http://localhost:8092 \
```

`GINAPSE_RERANK_TOPN=200` es importante: top-40 **empeora** el recall (ver `MOTORES-BUSQUEDA.md`).

### 5. Reiniciar / limpiar

```bash
docker rm -f bench-ch-262 bench-tei-174 bench-tei-rerank   # BD en el contenedor → queda limpia
# o, sin recrear contenedores:
curl -s 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=DROP DATABASE ginapse'
curl -s 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=CREATE DATABASE ginapse'
```

---

## B) Sin Docker (Linux nativo)

Útil cuando no hay Docker o se quiere TEI compilado para la CPU local (float32 nativo vs int8 de la imagen).

### 1. ClickHouse 26.2 vía apt (version pinned)

```bash
sudo apt-get install -y apt-transport-https ca-certificates curl gnupg
curl -fsSL 'https://packages.clickhouse.com/rpm/lts/repodata/repomd.xml.key' \
  | sudo gpg --dearmor -o /usr/share/keyrings/clickhouse-keyring.gpg
ARCH=$(dpkg --print-architecture)
echo "deb [signed-by=/usr/share/keyrings/clickhouse-keyring.gpg arch=${ARCH}] https://packages.clickhouse.com/deb stable main" \
  | sudo tee /etc/apt/sources.list.d/clickhouse.list
sudo apt-get update
sudo apt-get install -y clickhouse-common-static=26.2.19.43 \
                        clickhouse-server=26.2.19.43 \
                        clickhouse-client=26.2.19.43
```

**Configuración obligatoria + arranque** (autocontenida; funciona tanto en host
con systemd como en contenedor/WSL sin PID 1 systemd). Crea los 4 XML, los
copia a `/etc/clickhouse-server/`, reinicia CH y verifica:

```bash
mkdir -p ~/bench-262/ch-config/{config.d,users.d}

cat > ~/bench-262/ch-config/config.d/no-stderr-flood.xml <<'XML'
<clickhouse>
  <logger><level>warning</level><console>false</console><size>100M</size><count>1</count></logger>
</clickhouse>
XML
cat > ~/bench-262/ch-config/users.d/ginapse.xml <<'XML'
<clickhouse>
  <users><ginapse>
    <password>changeme</password>
    <networks><ip>::/0</ip></networks>
    <profile>default</profile><quota>default</quota>
    <access_management>1</access_management>
  </ginapse></users>
</clickhouse>
XML
cat > ~/bench-262/ch-config/users.d/no-async-insert.xml <<'XML'
<clickhouse>
  <profiles><default><async_insert>0</async_insert></default></profiles>
</clickhouse>
XML
cat > ~/bench-262/ch-config/config.d/no-system-logs.xml <<'XML'
<clickhouse>
  <query_log remove="remove"/><query_thread_log remove="remove"/>
  <query_metric_log remove="remove"/><part_log remove="remove"/>
  <metric_log remove="remove"/><asynchronous_metric_log remove="remove"/>
  <trace_log remove="remove"/><processors_profile_log remove="remove"/>
</clickhouse>
XML

sudo cp ~/bench-262/ch-config/config.d/*.xml /etc/clickhouse-server/config.d/
sudo cp ~/bench-262/ch-config/users.d/*.xml /etc/clickhouse-server/users.d/
sudo chown -R clickhouse:clickhouse /var/lib/clickhouse /var/log/clickhouse-server /var/run/clickhouse-server

# No uses 'systemctl': en contenedores sin PID 1 systemd da
# "System has not been booted with systemd as init system (PID 1). Can't operate."
sudo service clickhouse-server start || \
  sudo -u clickhouse /usr/bin/clickhouse-server --config-file=/etc/clickhouse-server/config.xml --daemon
sleep 8

# Comprobación correcta (/ping?user=... devuelve 404 por diseño en 26.2)
curl -sf 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=SELECT%20version()' && echo " <- CH ok"
clickhouse-client -q "SELECT value FROM system.settings WHERE name = 'async_insert'"   # debe ser 0
clickhouse-client -q "SELECT name FROM system.tables WHERE database='system' AND name LIKE '%log%'"   # solo error_log, text_log
clickhouse-client -q "CREATE DATABASE IF NOT EXISTS ginapse"
```

### 2. TEI v1.7.4 compilado desde fuente (una sola vez, ~15–30 min)

```bash
sudo apt-get install -y build-essential libssl-dev pkg-config cmake git
curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh
source "$HOME/.cargo/env"

git clone --depth 1 --branch v1.7.4 \
  https://github.com/huggingface/text-embeddings-inference.git ~/tei-1.7.4
cd ~/tei-1.7.4
cargo install --path router -F ort --locked
# Si --locked se queja del lockfile: cargo +stable install --path router -F ort
```

> `rust-toolchain.toml` de v1.7.4 fija rustc 1.85.1; sin `--locked`, Cargo resuelve crates recientes que piden un rustc mayor.

Arrancar en `--port 8091` (el binario nativo escucha 3000 por defecto) y **mover el puerto de Prometheus a 9001** porque ClickHouse ocupa el 9000:

```bash
nohup text-embeddings-router \
  --model-id BAAI/bge-base-en-v1.5 \
  --port 8091 --prometheus-port 9001 \
  --max-batch-tokens 16384 --max-concurrent-requests 512 --auto-truncate \
  > ~/tei-1.7.4/tei.log 2>&1 &

for i in $(seq 1 60); do curl -sf http://127.0.0.1:8091/info >/dev/null && break; sleep 10; done
curl -sf http://127.0.0.1:8091/info && echo " <- TEI listo"
```

`drainTEIQueue()` del bench lee `/metrics` en `TEI_URL` (8091) y funciona igual que en Docker.

En contenedores sin systemd, usa `tmux`/`screen` para que TEI no muera al cerrar la terminal.

### 3. Compilar ginapse-go y lanzar el A/B de puntuación desde cero

Compilar el binario y bajar el dataset:

```bash
mkdir -p ~/bench-262
if [ ! -d /workspace/ginapse-cf ]; then
  git clone https://github.com/sosan/ginapse-cf /workspace/ginapse-cf
fi
cd /workspace/ginapse-cf/go
go version   # requiere Go >= 1.26 (go.mod); evitar 'apt install golang' (puede traer versión antigua);
             # si falta, instalar el tarball oficial desde https://go.dev/dl/
go build -o ~/bench-262/ginapse ./cmd/ginapse
curl -sL -o ~/bench-262/locomo10.json \
  https://raw.githubusercontent.com/snap-research/locomo/main/data/locomo10.json
cd ~/bench-262
```

Arrancar el TEI de reranking una sola vez (puerto 8092 / Prometheus 9002, cache separado; sobrevive a los resets de ClickHouse):

```bash
mkdir -p ~/tei-rerank-data
nohup text-embeddings-router --model-id BAAI/bge-reranker-base \
  --port 8092 --prometheus-port 9002 \
  --huggingface-hub-cache ~/tei-rerank-data \
  > ~/tei-1.7.4/tei-rerank.log 2>&1 &
for i in $(seq 1 60); do curl -sf http://127.0.0.1:8092/info && break; sleep 10; done
```

Helper para dejar ClickHouse vacío (defínelo **en la misma shell** donde lances
A y B; si abres otra terminal, vuelve a pegarlo, o ejecuta las dos `curl`
directamente). Si la BD ya está vacía (contenedor nuevo o `DROP` previo), no
hace falta llamarlo antes de A; **sí es obligatorio entre A y B**, porque A
deja 1451 observaciones + episodios:

```bash
reset_ch() {
  curl -s 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=DROP DATABASE ginapse'
  curl -s 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=CREATE DATABASE ginapse'
}
```

**Comprobación pre-vuelo** (obligatoria antes de cada variante; si el bench
parece «no responder», casi siempre es disco lleno o binario desactualizado):

```bash
cd /workspace/ginapse-cf && git pull origin main && cd go && go build -o ~/bench-262/ginapse ./cmd/ginapse
df -h /                                                                 # >= 5 GB libres
du -sh /var/log/clickhouse-server/*                                     # stderr.log NO debe crecer
curl -sf 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=SELECT%20version()' && echo " <- CH ok"
clickhouse-client -q "SELECT value FROM system.settings WHERE name = 'async_insert'"   # 0
clickhouse-client -q "SELECT name FROM system.tables WHERE database='system' AND name LIKE '%log%'"   # error_log, text_log
curl -sf http://127.0.0.1:8091/info >/dev/null && echo " <- TEI 8091 ok"
```

Si `stderr.log` crece sin límite o `df` está al 100 %, aplicar **Recuperación
tras disco lleno** al final de este documento antes de lanzar nada.

Baseline ya medido en este host con `GINAPSE_W_FTS=0.30` (peso anterior; hoy el
default es 0.45), sin rerank y desde BD limpia:
**R@50 0,8270 / R@200 0,9767 / MRR 0,4261 / eval 35m44s**.

**Variante A — `w_fts=0.45` desde cero (~42 min):**

```bash
GINAPSE_BACKEND=clickhouse-tei CLICKHOUSE_URL=http://localhost:8123 \
CLICKHOUSE_DB=ginapse CLICKHOUSE_USER=ginapse CLICKHOUSE_PASSWORD=changeme \
TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
CLICKHOUSE_VECTOR_DIMS=768 CLICKHOUSE_NO_ANN=1 GINAPSE_SCHED=inline \
GINAPSE_W_FTS=0.45 \
./ginapse eval-locomo --data ./locomo10.json --samples 3 --k 200 \
  2> ./tune-a-stderr.log | tee ./tune-a-report.json
```

Resultado medido en este host: **R@50 0,8422 / R@200 0,9821 / MRR 0,4700 / R@1 0,3502** (+1,52 pp R@50 y +4,39 pts MRR sobre el baseline).

**Variante B — `w_fts=0.45` + `rerank=1` top-200 desde cero (~55–60 min):**

```bash
reset_ch
cd ~/bench-262
GINAPSE_BACKEND=clickhouse-tei CLICKHOUSE_URL=http://localhost:8123 \
CLICKHOUSE_DB=ginapse CLICKHOUSE_USER=ginapse CLICKHOUSE_PASSWORD=changeme \
TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
CLICKHOUSE_VECTOR_DIMS=768 CLICKHOUSE_NO_ANN=1 GINAPSE_SCHED=inline \
GINAPSE_W_FTS=0.45 GINAPSE_RERANK=1 GINAPSE_RERANK_TOPN=200 \
TEI_RERANK_URL=http://localhost:8092 \
./ginapse eval-locomo --data ./locomo10.json --samples 3 --k 200 \
  2> ./tune-b-stderr.log | tee ./tune-b-report.json
```

Resultado medido en este host: **R@50 0,8239 / R@200 0,9821 / MRR 0,4549 /
R@1 0,3360**. El reranker no mejoró sobre A (R@200 idéntico, R@50 −1,83 pp):
con `bge-reranker-base` float32 nativo desplaza evidencia fuera del top-50;
`GINAPSE_W_FTS=0.45` sin rerank (variante A) es la mejor configuración medida.

**Validación de consolidación C2-lite** (commit `e9f133e`, revertido en
`0b94402`: mejoró R@200 pero bajó R@50; `w_fts=0.45` ya es el default, sin
env vars adicionales ni rerank):

```bash
reset_ch
cd ~/bench-262
GINAPSE_BACKEND=clickhouse-tei CLICKHOUSE_URL=http://localhost:8123 \
CLICKHOUSE_DB=ginapse CLICKHOUSE_USER=ginapse CLICKHOUSE_PASSWORD=changeme \
TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
CLICKHOUSE_VECTOR_DIMS=768 CLICKHOUSE_NO_ANN=1 GINAPSE_SCHED=inline \
./ginapse eval-locomo --data ./locomo10.json --samples 3 --k 200 \
  2> ./c2lite-stderr.log | tee ./c2lite-report.json
```

| Experimento | R@50 | R@200 | MRR |
|---|---|---|---|
| Baseline `w_fts=0.30` | 0,8270 | 0,9767 | 0,4261 |
| A `w_fts=0.45` (default actual) | **0,8422** | 0,9821 | **0,4700** |
| B `+ rerank=1` top-200 | 0,8239 | 0,9821 | 0,4549 |
| C1 (comprimir episodios a 1900 chars, **revertido**) | 0,8104 | 0,9796 | 0,4566 |
| C2-lite (vector de turnos finales en `vectors_room`, **revertido**) | 0,8175 | **0,9889** | 0,4521 |
| C4 `--exclude-adversarial` (`samples=3`, N=382) | 0,8017 | 0,9817 | 0,4518 |
| Engram (referencia, cats 1-4) | 0,9329 | 0,9759 | 0,5427 |

> **No reutilices nombres de log de variantes anteriores** (`c1-stderr.log`,
> `tune-b-stderr.log`, …): si el bench «no responde», comprueba primero la
> comprobación pre-vuelo y que estás ejecutando el binario recién compilado.

---

### Backend DuckDB + DuckIR (`-tags duckdb`)

Requiere compilar con el tag y CPU con **AVX2** (DuckDB 2.0.1):

```bash
cd /workspace/ginapse-cf/go
go build -tags duckdb -o ~/bench-262/ginapse-duckdb ./cmd/ginapse
cd ~/bench-262
GINAPSE_BACKEND=duckdb-tei GINAPSE_DUCKDB_DUCKIR=1 \
DUCKDB_PATH=$PWD/locomo.duckdb \
TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
CLICKHOUSE_VECTOR_DIMS=768 GINAPSE_SCHED=inline \
./ginapse-duckdb eval-locomo --data ./locomo10.json --samples 3 --k 200 \
  2> ./duckir-stderr.log | tee ./duckir-report.json
```

`INSTALL duckir FROM community` se hace una sola vez (requiere red); si falla,
el backend cae a `DOUBLE[]` + scan exacto con un aviso en stderr. Borrar
`~/bench-262/locomo.duckdb` para repetir desde cero.

---

## C) Backend embebido chDB (alternativa sin servidor ClickHouse)

chDB reutiliza **el mismo adaptador `clickhouse.Store`** (`go/internal/chdb`),
así que hereda `RankBM25` en Go sobre `fts_postings`, `GINAPSE_W_FTS=0.45` y
el R@50 deduplicado. Requiere CPU con **AVX2** (el binario lo comprueba y da
un error claro en lugar de `SIGILL`).

### C.1) `chdb-tei` — mismo embedder que el bench ClickHouse (768 d)

Sin servidor ClickHouse ni Docker; TEI sigue en 8091. Borrar `CHDB_PATH` para
partir de BD limpia en cada corrida:

```bash
cd /workspace/ginapse-cf && git pull origin main && cd go
go build -o ~/bench-262/ginapse ./cmd/ginapse
rm -rf ~/bench-262/chdb-data
mkdir -p ~/bench-262/chdb-data

cd ~/bench-262
CHDB_PATH=$PWD/chdb-data GINAPSE_BACKEND=chdb-tei \
TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
CLICKHOUSE_VECTOR_DIMS=768 GINAPSE_SCHED=inline \
./ginapse eval-locomo --data ./locomo10.json --samples 3 --k 200 --exclude-adversarial \
  2> ./chdb-tei-stderr.log | tee ./chdb-tei-report.json
```

Referencia en este dataset: ClickHouse 26.2 alineado (`w_fts=0.45`, N=382) →
R@50 **0,8017** / R@200 0,9817 / MRR 0,4518. Motor chDB embebido ~26.5.x:
servirá para confirmar si el gap con Engram (0,9329) es del motor o del core.

### C.2) `chdb` — 100 % sin Docker ni TEI (FastEmbed ONNX, 384 d)

```bash
rm -rf ~/bench-262/chdb-data && mkdir -p ~/bench-262/chdb-data
CHDB_PATH=$PWD/chdb-data GINAPSE_BACKEND=chdb GINAPSE_SCHED=inline \
  ./ginapse eval-locomo --data ./locomo10.json --samples 3 --k 200 \
  2> ../chdb-stderr.log | tee ../chdb-report.json
```

Embedder in-process BGE-small-en-v1.5 (384 d): **no comparable con el CI**
(768 d vía TEI), útil solo como smoke test local sin servicios externos.

---

## Variables de entorno del bench

| Variable | Valor recomendado | Para qué |
|---|---|---|
| `GINAPSE_BACKEND` | `clickhouse-tei` | Motor + embedder (falla rápido si TEI no responde) |
| `CLICKHOUSE_URL` | `http://localhost:8123` | HTTP de ClickHouse |
| `CLICKHOUSE_DB` / `_USER` / `_PASSWORD` | `ginapse` / `ginapse` / `changeme` | Credenciales |
| `CLICKHOUSE_NO_ANN` | `1` | Scan vectorial exacto (determinista; el bench no usa HNSW) |
| `CLICKHOUSE_VECTOR_DIMS` | `768` | Dims del embedder |
| `TEI_URL` | `http://localhost:8091` | Embeddings y `/metrics` (drenaje de cola) |
| `TEI_MODEL` / `TEI_DIMS` | `BAAI/bge-base-en-v1.5` / `768` | Metadatos del embedder |
| `GINAPSE_SCHED` | `inline` | Embeds síncronos: 100 % de vectores antes del eval |
| `GINAPSE_W_FTS` | `0.45` (default; `0` = ablación, `0.30` = baseline anterior) | Peso de la señal léxica BM25 en HybridV4 |
| `GINAPSE_RERANK` | `0` / `1` | Cross-encoder post-RRF |
| `GINAPSE_RERANK_TOPN` | `200` | Top-N a reordenar (default del core: 50; 40 empeora) |
| `TEI_RERANK_URL` | `http://localhost:8092` | Servicio `/rerank` |

### Barrida de `GINAPSE_W_FTS` sobre el subconjunto alineado (`--exclude-adversarial`, N=382)

`reset_ch` **una sola vez** antes de la barrida; no repetir `DROP DATABASE` entre
puntos (el ingest es idempotente por `topic_key` y `upsertFTSDocument` borra
antes de reinsertar). Si aparece `Code: 243`, reiniciar CH para liberar las
reservas de `DiskLocal`:

```bash
reset_ch
cd ~/bench-262
for w in 0.60 0.75; do
  GINAPSE_BACKEND=clickhouse-tei CLICKHOUSE_URL=http://localhost:8123 \
  CLICKHOUSE_DB=ginapse CLICKHOUSE_USER=ginapse CLICKHOUSE_PASSWORD=changeme \
  TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
  CLICKHOUSE_VECTOR_DIMS=768 CLICKHOUSE_NO_ANN=1 GINAPSE_SCHED=inline \
  GINAPSE_W_FTS=$w \
  ./ginapse eval-locomo --data ./locomo10.json --samples 3 --k 200 --exclude-adversarial \
    2> ./w${w/./}-stderr.log | tee ./w${w/./}-report.json
done
```

| `GINAPSE_W_FTS` | R@1 | R@50 | R@200 | MRR |
|---|---|---|---|---|
| 0,45 *(default)* | 0,3351 | **0,8017** | 0,9817 | 0,4518 |
| 0,60 | 0,3403 | 0,7985 | 0,9808 | 0,4568 |
| 0,75 | 0,3482 | 0,7894 | **0,9869** | 0,4591 |
| Engram | 0,4095 | **0,9329** | 0,9759 | **0,5427** |

**Conclusión**: al subir `w_fts` de 0,45 → 0,60 → 0,75, R@1/MRR/R@200
suben monotonamente (0,3351 → 0,3482 / 0,4518 → 0,4591 / 0,9817 → 0,9869),
pero **R@50 baja** (0,8017 → 0,7985 → 0,7894): más peso léxico afila el
top-1 pero desplaza evidencia fuera del top-50. El óptimo para R@50 es **0,45**
(default actual) y **ningún valor de `w_fts` se acerca a Engram**: el gap de
~13 pp en R@50 no es calibración de peso, sino calidad de la memoria/ranking.

### Alinear con Engram (N=1536, excluir adversariales)

El N=1536 de Engram corresponde a **categorías 1–4 con evidencia** de
`locomo10.json` (282 + 321 + 92 + 841 = 1536); la categoría 5 son las 446
preguntas adversariales (`adversarial_answer`, sin respuesta) que Engram
excluye y que nuestro bench incluía por defecto:

```bash
cd ~/bench-262
GINAPSE_BACKEND=clickhouse-tei CLICKHOUSE_URL=http://localhost:8123 \
CLICKHOUSE_DB=ginapse CLICKHOUSE_USER=ginapse CLICKHOUSE_PASSWORD=changeme \
TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
CLICKHOUSE_VECTOR_DIMS=768 CLICKHOUSE_NO_ANN=1 GINAPSE_SCHED=inline \
./ginapse eval-locomo --data ./locomo10.json --samples 10 --k 200 --exclude-adversarial \
  2> ./engram-aligned-stderr.log | tee ./engram-aligned-report.json
```

~2–3 h (10 muestras). `n` debe salir ~1536 (o ~1531 si alguna evidencia no
resuelve por `topic_key`). Comparar directamente con Engram (R@50 0,9329 /
MRR 0,5427 / R@1 0,4095 / R@200 0,9759).

### Repetir solo el eval

Añadir `--skip-ingest` reutiliza la BD y resuelve `dia_id → ID` por `topic_key` (útil para comparar `GINAPSE_W_FTS` / `GINAPSE_RERANK` sin reingestar; `ingested_turns` saldrá `0`). Para el número absoluto definitivo, correr sin `--skip-ingest` sobre BD limpia.

---

## Solución de problemas

| Síntoma | Causa / solución |
|---|---|
| `System has not been booted with systemd` | Contenedor sin systemd: usar `sudo service clickhouse-server start` o `sudo -u clickhouse clickhouse-server --config-file=... --daemon` |
| `GET /ping?user=...` → **404** | Esperado en CH 26.2: usar `/?user=...&password=...&query=SELECT%20version()` (sin espacio sin escapar) |
| `curl: (3) URL rejected: Malformed input` | Espacio sin escapar en la URL: usar `%20` o `curl -sG ... --data-urlencode 'query=SELECT version()'` |
| `tei not reachable ... /info: connection refused` | TEI no arrancó; revisar `~/tei-1.7.4/tei.log` y arrancar con `--port 8091` |
| `failed to build prometheus recorder: Address already in use` | TEI nativo quiere el puerto 9000, ocupado por CH: añadir `--prometheus-port 9001` |
| `rustc 1.85.1 ... compatible dependency versions` | Usar `cargo install --path router -F ort --locked` o `cargo +stable ...` |
| `Code: 243 ... NOT_ENOUGH_SPACE` (`Cannot reserve 1.00 MiB`) | Con `df` libre, viene de `SystemLog::flushImpl` (`part_log`/`metric_log`/`trace_log`) al agotarse las reservas de `DiskLocal` tras `DROP DATABASE`/inserts fallidos; aplicar la config por defecto (`no-system-logs.xml`), **reiniciar CH** y evitar `DROP DATABASE` entre variantes |
| `/var/log/clickhouse-server/stderr.log` crece sin límite | Bucle de logging tras quedarse sin disco; truncar y reiniciar CH (ver abajo) |
| El bench «no responde» / no escribe reporte | Comprobar `df -h /` y `du -sh /var/log/clickhouse-server/*`; aplicar recuperación de disco lleno antes de relanzar |
| Salida en `c1-stderr.log` o resultados repetidos | Se ejecutó un comando/binario de una variante antigua: `git pull && go build` y usar el nombre de log de la variante actual |
| `r_at_50 > 1` en reportes antiguos | Bug de duplicados por expansión de episodios, corregido en `34aa7b9` (R@50/P@50 deduplican) |
| `SIGILL` con `GINAPSE_BACKEND=chdb` | CPU sin AVX2; usar `clickhouse-tei` |

### Recuperación tras disco lleno (`Code: 243 / NOT_ENOUGH_SPACE`)

En contenedores pequeños (p. ej. overlay de 60 GB), los `DROP DATABASE`
repetidos, los caches de modelos TEI y el `target/` de compilación de Rust
pueden llenar el disco. Cuando ClickHouse no puede reservar espacio para un
insert, además entra en un **bucle de realimentación del logger**: al fallar
`RotateBySizeStrategy::mustRotate` sobre `clickhouse-server.log` /
`clickhouse-server.err.log`, escribe un stack trace por cada intento en
`stderr.log`, que puede crecer a >20 GB en horas.

Diagnóstico:

```bash
df -h /
du -xhd1 /var/log /root /var/lib/clickhouse 2>/dev/null | sort -hr | head -25
ls -lhS /var/log/clickhouse-server/
```

Liberar espacio (el binario `text-embeddings-router` ya está en `~/.cargo/bin`,
así que borrar `target/` no afecta a TEI 8091/8092):

```bash
rm -rf ~/tei-1.7.4/target /root/.cargo/registry/cache /root/.cargo/registry/src /root/.cache/go-build
sudo find /var/log/clickhouse-server -type f -name '*.log.*' -delete
sudo truncate -s 0 /var/log/clickhouse-server/clickhouse-server.log \
                  /var/log/clickhouse-server/clickhouse-server.err.log \
                  /var/log/clickhouse-server/stderr.log
df -h /
```

Si `df` está al 100 % pero `system.parts WHERE active` suma poco, el espacio
está ocupado por **partes huérfanas** en `/var/lib/clickhouse/store` (dejadas
por `DROP DATABASE` durante inserts fallidos). Con CH parado:

```bash
sudo service clickhouse-server stop
sudo rm -rf /var/lib/clickhouse/store/*
sudo chown -R clickhouse:clickhouse /var/lib/clickhouse /var/log/clickhouse-server /var/run/clickhouse-server
sudo service clickhouse-server start || \
  sudo -u clickhouse /usr/bin/clickhouse-server --config-file=/etc/clickhouse-server/config.xml --daemon
sleep 8
curl -sf 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=SELECT%20version()' && echo " <- CH ok"
clickhouse-client -q "CREATE DATABASE IF NOT EXISTS ginapse"
du -sh /var/lib/clickhouse/store
```

Si hiciera falta borrar también los datos de ClickHouse (⚠ **destruye la BD
`ginapse` completa**; solo en un contenedor de bench):

```bash
sudo service clickhouse-server stop
sudo rm -rf /var/lib/clickhouse/*
sudo chown -R clickhouse:clickhouse /var/lib/clickhouse /var/log/clickhouse-server /var/run/clickhouse-server
sudo service clickhouse-server start || \
  sudo -u clickhouse /usr/bin/clickhouse-server --config-file=/etc/clickhouse-server/config.xml --daemon
sleep 5
curl -sf 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=SELECT%20version()' && echo " <- CH ok"
clickhouse-client -q "CREATE DATABASE IF NOT EXISTS ginapse"
```

Si `CH ok` no aparece o da `Connection refused (localhost:9000)`, revisar
`tail -40 /var/log/clickhouse-server/clickhouse-server.err.log` y
`tail -40 /var/log/clickhouse-server/stderr.log` y relanzar directamente como
usuario `clickhouse`. Tras recuperar espacio y verificar `CH ok`, relanzar la
variante pendiente con `reset_ch`.

**Prevención (ya incluida en la configuración por defecto)**: si aparece
`WaitForAsyncInsert / NOT_ENOUGH_SPACE` con disco libre o `stderr.log` vuelve a
crecer, significa que **los ficheros de `~/bench-262/ch-config/` no están
aplicados en este contenedor**. Cópialos, trunca los logs y reinicia CH:

```bash
sudo cp ~/bench-262/ch-config/config.d/*.xml /etc/clickhouse-server/config.d/
sudo cp ~/bench-262/ch-config/users.d/*.xml /etc/clickhouse-server/users.d/
sudo truncate -s 0 /var/log/clickhouse-server/stderr.log \
                  /var/log/clickhouse-server/clickhouse-server.log \
                  /var/log/clickhouse-server/clickhouse-server.err.log
sudo service clickhouse-server stop
sudo service clickhouse-server start || \
  sudo -u clickhouse /usr/bin/clickhouse-server --config-file=/etc/clickhouse-server/config.xml --daemon
sleep 8
clickhouse-client -q "SELECT value FROM system.settings WHERE name = 'async_insert'"   # 0
curl -sf 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=SELECT%20version()' && echo " <- CH ok"
```
