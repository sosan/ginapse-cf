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

## A) Con Docker (recomendado, paridad exacta con el CI)

### 1. Arrancar ClickHouse y TEI

```bash
mkdir -p ~/bench-262/tei-data
cd ~/bench-262

# Tags exactos del CI
docker run -d --name bench-ch-262 --restart no \
  -e CLICKHOUSE_DB=ginapse -e CLICKHOUSE_USER=ginapse \
  -e CLICKHOUSE_PASSWORD=changeme -e CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1 \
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

Usuario/DB igual que en el CI:

```bash
sudo tee /etc/clickhouse-server/users.d/ginapse.xml >/dev/null <<'XML'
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
```

Arranque (funciona tanto en host con systemd como en contenedor/WSL sin PID 1 systemd):

```bash
sudo service clickhouse-server start || \
  sudo -u clickhouse clickhouse-server --config-file=/etc/clickhouse-server/config.xml --daemon
# si hay error de permisos:
sudo chown -R clickhouse:clickhouse /var/lib/clickhouse /var/log/clickhouse-server /var/run/clickhouse-server
```

> **No uses `systemctl`** en contenedores: si PID 1 no es systemd devuelve
> `System has not been booted with systemd as init system (PID 1). Can't operate.`
> El comando `service ... || sudo -u clickhouse ... --daemon` de arriba cubre ambos casos.

Comprobación correcta (**`/ping?user=...` devuelve 404 por diseño en 26.2**):

```bash
curl -sf 'http://127.0.0.1:8123/?user=ginapse&password=changeme&query=SELECT version()' && echo " <- CH ok"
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

Reranker opcional (segunda instancia, puerto 8092 / Prometheus 9002, cache separado):

```bash
mkdir -p ~/tei-rerank-data
nohup text-embeddings-router --model-id BAAI/bge-reranker-base \
  --port 8092 --prometheus-port 9002 \
  --huggingface-hub-cache ~/tei-rerank-data \
  > ~/tei-1.7.4/tei-rerank.log 2>&1 &
for i in $(seq 1 60); do curl -sf http://127.0.0.1:8092/info >/dev/null && break; sleep 10; done
```

En contenedores sin systemd, usa `tmux`/`screen` para que TEI no muera al cerrar la terminal.

### 3. Compilar ginapse-go y lanzar el bench

Idéntico al paso A.2/A.3 (y A.4 si activas rerank).

---

## C) Atajo 100 % embebido (sin ClickHouse ni TEI)

`GINAPSE_BACKEND=chdb` usa chDB en proceso + FastEmbed ONNX in-process (BGE-small-en-v1.5, **384 d**), sin servidores ni Docker:

```bash
cd go && go build -o ../ginapse ./cmd/ginapse
GINAPSE_BACKEND=chdb GINAPSE_SCHED=inline \
  ../ginapse eval-locomo --data ../locomo10.json --samples 3 --k 200 \
  2> ../chdb-stderr.log | tee ../chdb-report.json
```

- Requiere CPU con **AVX2** (si no, `SIGILL`; el binario lo comprueba y da un error claro).
- **No comparable con el CI**: otro motor (chDB ~26.5.x) y otro embedder (384 d vs TEI 768 d). Útil solo para perfilado local.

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
| `GINAPSE_W_FTS` | `0.30` (default) / `0.45` | Peso de la señal léxica BM25 en HybridV4 |
| `GINAPSE_RERANK` | `0` / `1` | Cross-encoder post-RRF |
| `GINAPSE_RERANK_TOPN` | `200` | Top-N a reordenar (default del core: 50; 40 empeora) |
| `TEI_RERANK_URL` | `http://localhost:8092` | Servicio `/rerank` |

### Repetir solo el eval

Añadir `--skip-ingest` reutiliza la BD y resuelve `dia_id → ID` por `topic_key` (útil para comparar `GINAPSE_W_FTS` / `GINAPSE_RERANK` sin reingestar; `ingested_turns` saldrá `0`). Para el número absoluto definitivo, correr sin `--skip-ingest` sobre BD limpia.

---

## Solución de problemas

| Síntoma | Causa / solución |
|---|---|
| `System has not been booted with systemd` | Contenedor sin systemd: usar `sudo service clickhouse-server start` o `sudo -u clickhouse clickhouse-server --config-file=... --daemon` |
| `GET /ping?user=...` → **404** | Esperado en CH 26.2: usar `/?user=...&password=...&query=SELECT version()` |
| `tei not reachable ... /info: connection refused` | TEI no arrancó; revisar `~/tei-1.7.4/tei.log` y arrancar con `--port 8091` |
| `failed to build prometheus recorder: Address already in use` | TEI nativo quiere el puerto 9000, ocupado por CH: añadir `--prometheus-port 9001` |
| `rustc 1.85.1 ... compatible dependency versions` | Usar `cargo install --path router -F ort --locked` o `cargo +stable ...` |
| `r_at_50 > 1` en reportes antiguos | Bug de duplicados por expansión de episodios, corregido en `34aa7b9` (R@50/P@50 deduplican) |
| `SIGILL` con `GINAPSE_BACKEND=chdb` | CPU sin AVX2; usar `clickhouse-tei` |
