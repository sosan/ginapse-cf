# OpenViking-inspired features (v0.7)

Ideas adopted from [OpenViking](https://github.com/volcengine/OpenViking)
(AGPLv3 — **ideas only, no code copied**; the license forbids wholesale
translation). Mapped onto ginapse's palace metaphor: OpenViking's directories
are our **rooms** (`topic_key.split("/")[0]`), its `viking://` virtual FS is
our **`ginapse://` URI scheme**, its `find` vs `search` split is our
`mem_search` (direct) vs `mem_search_planned` (planned), and its
session-as-file is `mem_session_export`.

Related papers: VikingMem (arXiv:2605.29640), TrieHI (arXiv:2606.16903),
VikingRAG (arXiv:2609.11390).

## URI scheme — `ginapse://…`

Stable addressing for every memory entity. Emitted by the new v0.7 tools
and by `CompactResult.uri` on search results.

| URI | Resolves to |
|---|---|
| `ginapse://obs/<id>` | Full observation (L0) |
| `ginapse://session/<id>` | Session + its observations (L2) |
| `ginapse://project/<project>` | Project stats: room list, counts |
| `ginapse://project/<project>/room/<room>` | Room overview (L0/L1) |
| `ginapse://stats` / `ginapse://health` | Same as the MCP resources |

Tool: `mem_resolve_uri(uri)`.

## Room-level L0/L1 — `mem_room_overview`

OpenViking keeps `.abstract.md` (L0) and `.overview.md` (L1) per directory.
Here rooms are computed **on demand, extractively and deterministically**
(no LLM call, no schema change):

- **L0 abstract** — `"<room>: N observations; latest: <title>"`
- **L1 overview** — top-5 observations by saliency (tie → id asc), each with
  its `ginapse://obs/<id>` URI

`mem_room_overview(project)` lists all rooms with abstracts;
`mem_room_overview(project, room, detail)` returns one room's overview +
observations.

## Scope resolution — query → room

TrieHI-light: tokenize the query (lowercase, split on non-alphanumeric),
score each room by token overlap with the room name (exact / substring
either way), best score wins; ties → room name ascending; score 0 → no room.
Used by `mem_search_planned` when no explicit `room` is given. Also exposed
as the optional `room` filter on `mem_search` (post-filter on results).

## Planned search — `mem_search_planned`

OpenViking's `search` (planned) vs `find` (direct). Two rounds over the flat
hybrid path (`mem_searchFlat`, no graph — deterministic):

1. **Round 1** scoped to the resolved room (`scope: "room"`).
2. **Round 2** project-wide (`scope: "project"`/`"all"`) only if round 1
   returned fewer than `min(3, limit)` results.

Results are merged deduped by id, capped at `limit`; the output includes the
`rounds[]` it ran (scope, room, count, top_score). Reinforce + search-log
side effects match `mem_search`.

## Session export — `mem_session_export`

OpenViking: "sessions become files you can read". `mem_session_export(
session_id)` renders the session as a Markdown document addressed by
`ginapse://session/<id>`: header fields (project, agent, started/ended ISO,
goal, summary, discoveries, accomplished, next steps, files) plus every
observation in the session timeline with its `ginapse://obs/<id>` URI.

## Eval harness (LoCoMo-style)

`pnpm eval:recall` (TS, `tests/eval/recall.ts`) and
`go test ./internal/eval/ -run TestRecall` (Go, `go/internal/eval/recall_test.go`)
run 20 fixed QA pairs over the parity seed dataset through flat hybrid search
and report **accuracy@5 / accuracy@10 / MRR**, failing below the regression
gate (acc@5 ≥ 15%; observed baseline with the deterministic hash embedder:
TS 0.20 / 0.45 / 0.209, Go 0.30 / 0.50 / 0.218). `scripts/eval_recall.sh`
runs both. Keep the QA lists in the two files in sync.

## Deliberately not adopted

Resource/skill ingestion, `viking://` as storage backend, multi-tenant
ACLs, and any OpenViking code (AGPLv3 clause).
