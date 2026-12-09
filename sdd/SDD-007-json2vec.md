# SDD-007 — json2vec Integration

**Scope:** All versions  
**Theme:** Moving from flat text embeddings to structure-aware attributed embeddings  
**Status:** 🔄 Phase 1 active, Phase 2/3 not implemented  
**Estimated effort:** XL (depends on json2vec project maturity)

---

## Why json2vec matters here

Current embedders (Ollama, TEI, Workers AI) treat an observation as flat text:

```
"JWT uses RS256 | architecture | my-app | architecture/auth-jwt | What: switched..."
→ [0.12, -0.34, 0.89, ...]  (768 dims, single vector)
```

This loses the hierarchical structure. The `project` field has the same weight
as the `content` field. A search for "auth" in project "my-app" is semantically
identical to a search for "auth" across all projects.

json2vec fixes this by treating the schema as the encoder:

```
Observation (structured JSON)
    ↓
json2vec graph (rotary attention per context node)
    ↓
4 attributed embeddings — one per palace level:
  root:   [0.45, 0.61, ...]  ← global fingerprint
  wing:   [0.12, 0.89, ...]  ← project+agent identity
  room:   [0.34, 0.21, ...]  ← topic family
  drawer: [0.67, 0.43, ...]  ← content meaning
```

The key insight: **two observations can be similar globally but diverge at the
room level** — meaning they're in different topics. This is not expressible with
a single vector.

---

## Phase system

### Phase 1 (current) — flat text, single model

```typescript
// OllamaEmbedder or TEIEmbedder in Phase 1
// 4 different text prompts → same model → 4 vectors
embed(obs): Promise<EmbeddingMap> {
  return {
    root:   model.embed(buildRootText(obs)),    // all fields concatenated
    wing:   model.embed(buildWingText(obs)),    // project+type+scope
    room:   model.embed(buildRoomText(obs)),    // room+topic_key+type+title
    drawer: model.embed(buildDrawerText(obs)),  // content+verbatim
  };
}
```

**Problem:** Wing and drawer embeddings are in the same vector space.
A query about "my-app" (wing-level) will also match content about "my-app"
mentioned in a different project's observations (drawer-level).

### Phase 2 — json2vec base checkpoint

```typescript
// Triggered when obs_count >= 500 AND JSONVEC_URL is set
// Uses pre-trained json2vec checkpoint on the ginapse schema
// No fine-tuning — base checkpoint learned from diverse schemas

embed(obs): Promise<EmbeddingMap> {
  const response = await fetch(`${JSONVEC_URL}/embed`, {
    body: JSON.stringify({
      // The observation maps directly to json2vec schema fields
      wing:       obs.project,
      scope:      obs.scope,
      type:       obs.type,
      agent:      obs.agent,
      room:       obs.room,
      title:      obs.title,
      content:    obs.content,
      verbatim:   obs.verbatim,
      topic_key:  obs.topic_key,
      created_at: obs.created_at,
      // Request specific output addresses
      output: ["root", "root/wing", "root/room", "root/drawer"],
    }),
  });
  return { root, wing, room, drawer };  // attributed, not flat
}
```

### Phase 3 — fine-tuned json2vec

```typescript
// Triggered when obs_count >= 5000
// json2vec fine-tuned on THIS project's observations
// Weekly retrain via cron job

// The training data: past observations + FTS5 search logs
// Training objective: masked value reconstruction
//   mask 15% of field values → predict from context
//   mask entire fields (p_prune=0.2) → zero-shot ablation

// After fine-tuning: model knows the project's vocabulary,
// conventions, agent names, topic families
```

---

## json2vec schema spec for ginapse-cf

### Structure definition

This is what we'd pass to json2vec's `Structure` class:

```python
# ginapse_schema.py (json2vec Python config)
from json2vec import Structure, Context, Field

ginapse_structure = Structure("memory", [
    Context("wing", [
        # Identity: who + where + when
        Field("project",     type="category", query="project"),
        Field("scope",       type="category", query="scope"),
        Field("type",        type="category", query="type"),
        Field("agent",       type="category", query="agent"),
        Field("created_at",  type="dateparts", query="created_at"),
    ]),
    Context("room", [
        # Topic: what family of knowledge
        Field("room",        type="text",     query="room"),
        Field("topic_key",   type="text",     query="topic_key"),
        Field("revision_count", type="number", query="revision_count"),
    ]),
    Context("drawer", [
        # Content: the actual knowledge
        Field("title",       type="text",     query="title"),
        Field("content",     type="text",     query="content"),
        Field("verbatim",    type="text",     query="verbatim"),
    ]),
    Context("signals", [
        # Cognitive signals: v0.2 saliency data
        Field("strength",         type="number", query="strength"),
        Field("saliency",         type="number", query="saliency"),
        Field("evidence_count",   type="number", query="evidence_count"),
        Field("relation_degree",  type="number", query="relation_degree"),
        Field("access_count",     type="number", query="access_count"),
    ]),
])

# Output addresses: one per palace level
output_addresses = [
    "root",           # global similarity
    "root/wing",      # project/identity scope
    "root/room",      # topic family scope
    "root/drawer",    # content/semantic scope
]
```

### TensorField state tokens for ginapse

json2vec distinguishes 5 states per field. For ginapse-cf:

```
Field state mapping:
  valued   → field has data (most observations)
  null     → field explicitly missing (agent=null, verbatim=null)
  padded   → field present in schema but no children (empty room)
  masked   → corrupted during training (p_mask=0.15)
  pruned   → entire field removed during training (p_prune=0.20)

Practical meaning for ginapse-cf:
  verbatim=null     → null state (agent didn't provide code)
  room=null         → null state (observation without topic_key)
  agent="unknown"   → should be null, not "unknown"! Fix agent detection.
```

**Important implication:** The null/pruned distinction enables zero-shot ablation:

```typescript
// "Find memories about auth — but pretend I'm not in project 'my-app'"
// json2vec can answer this WITHOUT retraining
const queryEmbedding = await jsonvec.embedQuery("auth security", {
  pruned: ["wing"],  // pretend project context is unavailable
});
// Returns embeddings that generalize across projects
```

---

## LitServe deployment spec

### What to run

json2vec serves via [LitServe](https://github.com/Lightning-AI/LitServe):

```python
# json2vec_server.py
import litserve as ls
from json2vec import Session, GinapseEncoder

class GinapseEmbeddingAPI(ls.LitAPI):
    def setup(self, device):
        self.model = GinapseEncoder.from_checkpoint(
            "checkpoints/ginapse-v1.ckpt"
        )

    def decode_request(self, request):
        return request["observation"]

    def predict(self, obs):
        embeddings = self.model.embed(
            obs,
            output=["root", "root/wing", "root/room", "root/drawer"]
        )
        return {
            "root":         embeddings["root"].tolist(),
            "root/wing":    embeddings["root/wing"].tolist(),
            "root/room":    embeddings["root/room"].tolist(),
            "root/drawer":  embeddings["root/drawer"].tolist(),
        }

    def encode_response(self, output):
        return output

server = ls.LitServer(
    GinapseEmbeddingAPI(),
    accelerator="cpu",          # or "gpu" if available
    max_batch_size=64,          # batch concurrent requests
    batch_timeout=0.05,         # 50ms batch window
    workers_per_device=4,
)
server.run(port=8080)
```

### Docker for LitServe

```dockerfile
# Dockerfile.jsonvec
FROM python:3.11-slim

WORKDIR /app

RUN pip install json2vec litserve torch --extra-index-url \
  https://download.pytorch.org/whl/cpu

COPY ginapse_schema.py .
COPY checkpoints/ ./checkpoints/
COPY json2vec_server.py .

EXPOSE 8080

CMD ["python", "json2vec_server.py"]
```

```yaml
# docker-compose addition:
jsonvec:
  build:
    context: .
    dockerfile: Dockerfile.jsonvec
  container_name: ginapse-jsonvec
  restart: unless-stopped
  ports:
    - "8082:8080"
  volumes:
    - ./checkpoints:/app/checkpoints
  environment:
    CHECKPOINT_PATH: checkpoints/ginapse-v1.ckpt
  healthcheck:
    test: ["CMD", "curl", "-sf", "http://localhost:8080/health"]
    interval: 10s
    retries: 5
    start_period: 30s
```

---

## Training pipeline spec

### Data format (ndjson)

Each line is one observation in json2vec input format:

```json
{"project":"my-app","scope":"project","type":"architecture","agent":"claude-code","created_at":1716123456789,"room":"architecture","topic_key":"architecture/auth-jwt","revision_count":2,"title":"JWT uses RS256","content":"What: switched to RS256. Why: asymmetric safer.","verbatim":"// jwt.config.ts\nalgorithm: 'RS256'","strength":0.85,"saliency":0.78,"evidence_count":1,"relation_degree":3,"access_count":5}
```

### Export command

```bash
# Export observations as ndjson for json2vec training
npm run export-jsonvec [project]

# Or via CLI:
npx ginapse-cf export --format ndjson --output ~/.ginapse/training-data.ndjson
```

### Session config (json2vec)

```yaml
# sessions/ginapse_fit.yaml
dataset:
  root: ~/.ginapse/training-data.ndjson
  suffix: ndjson

structure: ginapse_structure

task: fit

masking:
  p_mask: 0.15     # mask 15% of individual field values

pruning:
  p_prune: 0.20    # prune entire fields 20% of the time
  targets:         # which fields to prune (for ablation training)
    - root/wing    # train without project context
    - root/drawer  # train without content (forces topic understanding)

output:
  - root
  - root/wing
  - root/room
  - root/drawer

training:
  epochs: 10
  batch_size: 32
  learning_rate: 1e-4
  checkpoint_dir: checkpoints/

logging:
  wandb: false     # set true for experiment tracking
```

### Retraining cron

```typescript
// In worker.ts scheduled handler:
async scheduled(event: ScheduledEvent, env: Env, ctx: ExecutionContext) {
  const hour = new Date(event.scheduledTime).getUTCHours();

  // Decay job: 3am UTC daily
  if (hour === 3) {
    const result = await buildCore(env, ctx).runDecayJob();
    console.log(`[decay] updated=${result.updated} archived=${result.archived}`);
  }

  // json2vec retrain check: 2am UTC every Sunday
  if (hour === 2 && new Date(event.scheduledTime).getUTCDay() === 0) {
    const stats = await buildCore(env, ctx).mem_stats();
    if (stats.total_observations >= 5000) {
      // Export training data → trigger external retraining job
      // (LitServe runs outside CF Workers — this calls an external endpoint)
      await fetch(`${env.JSONVEC_TRAIN_URL}/retrain`, {
        method: "POST",
        headers: { "Authorization": `Bearer ${env.JSONVEC_TRAIN_TOKEN}` },
        body: JSON.stringify({ checkpoint: "ginapse-v1.ckpt" }),
      });
    }
  }
}
```

---

## Attributed search using json2vec

The killer feature: search at a specific palace level without cross-contamination.

```typescript
// Standard search: semantic meaning of content
const drawerEmb = await embedder.embedQueryAtLevel("RS256 signing", "drawer");
const drawerHits = await vectors.query(drawerEmb, "drawer", { topK: 10 });

// Project-scoped search: find all memories in project "my-app"
// even if they don't mention "my-app" in the content
const wingEmb  = await embedder.embedQueryAtLevel("my-app", "wing");
const projectHits = await vectors.query(wingEmb, "wing", { topK: 10 });

// Topic-scoped search: find all memories in "architecture/*" room
const roomEmb  = await embedder.embedQueryAtLevel("architecture decisions", "room");
const topicHits = await vectors.query(roomEmb, "room", { topK: 10 });

// mem_compare using attributed embeddings
// "These two observations are globally similar (root: 0.91)
//  but diverge in their project context (wing: 0.23)"
// → they're about the same topic but in different projects
```

---

## IEmbedder additions needed for json2vec

```typescript
// New method in IEmbedder (v0.3+):
interface IEmbedder {
  // existing...

  // NEW: embed a query specifically for one palace level
  // json2vec uses different attention heads per level
  // TEI/Ollama: just use same model (no level distinction in Phase 1)
  embedQueryAtLevel(
    text:  string,
    level: "root" | "wing" | "room" | "drawer",
    opts?: { pruned?: string[] }
  ): Promise<number[]>;

  // NEW: which phase is active
  phase(): 1 | 2 | 3;

  // NEW: is this embedder compatible with another's vectors?
  // Used by SyncableStore to decide vector sync strategy
  isCompatibleWith(other: IEmbedder): boolean;
}
```

---

## Phase transition detection

```typescript
// In buildLocal() and all entrypoints:
async function selectEmbedder(store: IStore, config: EmbedderConfig): Promise<IEmbedder> {
  const stats = await store.stats();
  const obs   = stats.total_observations;

  if (obs < 500 || !config.jsonVecUrl) {
    console.error(`[ginapse] Phase 1 (${obs} obs < 500 or no JSONVEC_URL)`);
    return new OllamaEmbedder({ model: "nomic-embed-text", phase: 1, ...config });
  }

  if (obs < 5000) {
    console.error(`[ginapse] Phase 2 — json2vec base checkpoint (${obs} obs)`);
    return new OllamaEmbedder({ model: "json2vec", jsonVecUrl: config.jsonVecUrl, phase: 2, ...config });
  }

  // Phase 3: check if fine-tuned checkpoint exists
  const checkpointExists = await checkJsonVecCheckpoint(config.jsonVecUrl);
  if (checkpointExists) {
    console.error(`[ginapse] Phase 3 — json2vec fine-tuned (${obs} obs)`);
    return new OllamaEmbedder({ model: "json2vec-finetuned", jsonVecUrl: config.jsonVecUrl, phase: 3, ...config });
  }

  console.error(`[ginapse] Phase 2 — json2vec base (no fine-tuned checkpoint yet)`);
  return new OllamaEmbedder({ model: "json2vec", jsonVecUrl: config.jsonVecUrl, phase: 2, ...config });
}

async function checkJsonVecCheckpoint(url: string): Promise<boolean> {
  try {
    const resp = await fetch(`${url}/checkpoint/status`);
    const data = await resp.json() as { finetuned: boolean };
    return data.finetuned;
  } catch {
    return false;
  }
}
```

---

## Eval: measuring phase improvement

```bash
# Run eval before and after json2vec Phase 2 activation
npm run eval my-project -- --output eval-phase1.json

# Activate Phase 2
export JSONVEC_URL=http://localhost:8082

# Re-embed all observations with new model
npx ginapse-cf rehydrate-vectors --project my-project

# Run eval again
npm run eval my-project -- --output eval-phase2.json

# Compare
npx ginapse-cf eval-compare eval-phase1.json eval-phase2.json
```

Expected output:
```
Phase comparison for my-project:
  Phase 1 (Ollama nomic-embed-text):  R@5=74.2%  R@10=83.1%
  Phase 2 (json2vec base):            R@5=89.6%  R@10=94.3%
  Improvement:                        +15.4%     +11.2%

  By level divergence (mem_compare):
    Attribution now possible — 89% of comparisons identify divergence level
    vs. 0% in Phase 1 (single vector)
```

---

## Investigación 2026-12-09 — ¿existe json2vec utilizable hoy? NO

Búsqueda web (PyPI, GitHub, arXiv, benchmarks 2026):

- **PyPI `json2vec` 0.4.x** (Apache-2.0, "schema-first PyTorch"): es un
  *framework de entrenamiento* (LightningModule, schemas, typed losses). No
  publica **checkpoint base pre-entrenado** ni servicio HTTP. Servirlo nosotros
  = entrenar desde cero → eso es Phase 3, no Phase 2.
- **jun-pac/JSON2VEC**: implementación del paper 2019; sin pesos para el schema
  de ginapse.
- **EndingCredits/json2vec**: fork sin release utilizable.
- **Literatura reciente** (TDS, ene 2026, "Why You Should Flatten Structured
  Data"): aplanar datos estructurados a texto plano gana hasta ~20%
  precision/recall sobre embeddings estructurados. Phase 1 (4 textos por nivel:
  root/wing/room/drawer) ya está en el lado ganador; en Go lo implementa
  `internal/embedder/tei.go` (`teiRootText/teiWingText/teiRoomText/teiDrawerText`).
- **Tabular embeddings** (TabEmbed/TEmBed 2026): para tablas, no para
  observaciones JSON arbitrarias.

**Conclusión**: Phase 2 (adapter `JSONVEC_URL` con checkpoint base) es
inviable hoy porque el artefacto no existe en público. Las palancas con
retorno medible en LoCoMo son: modelo más fuerte (bge-large/e5-large) y
reranker cross-encoder sobre el top-k del hybrid.

**Decisión Go (2026-12-09)**: no implementar json2vec Phase 2/3 en
`ginapse-go`. Phase 1 (flatten por nivel) se queda; el ingest LoCoMo ya usa
rooms vía `topic_key=session_N/dia_id` y `SessionID=session_N`.

---

## Pending json2vec tasks

| # | Task | Phase | Priority |
|---|---|---|---|
| JV-001 | Export observations as ndjson (`npm run export-jsonvec`) | 2 | HIGH |
| JV-002 | `embedQueryAtLevel()` in IEmbedder interface | 2 | HIGH |
| JV-003 | `isCompatibleWith()` in IEmbedder for sync | 2 | MEDIUM |
| JV-004 | Phase transition detection in all entrypoints | 2 | HIGH |
| JV-005 | json2vec LitServe `Dockerfile.jsonvec` | 2 | MEDIUM |
| JV-006 | `docker-compose.jsonvec.yml` addition | 2 | MEDIUM |
| JV-007 | CF cron for weekly retraining trigger | 3 | LOW |
| JV-008 | Eval compare CLI (`eval-compare`) | 2 | MEDIUM |
| JV-009 | `phase()` method on all IEmbedder implementations | 2 | LOW |
| JV-010 | Training pipeline docs in SETUP.md | 2 | MEDIUM |
