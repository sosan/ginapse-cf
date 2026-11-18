// Package vector — HNSW (Hierarchical Navigable Small World) approximate
// nearest neighbor index, pure Go, no cgo. Cosine distance; higher core score
// = closer. Deleted nodes are tombstoned (filtered at query time) — the
// durable source of truth is the SQLite table (sqlitevec.go), and the graph
// is rebuilt from it on Open.
package vector

import (
	"container/heap"
	"math"
	"math/rand"
	"sort"
	"sync"
)

const (
	hnswM     = 16 // links per node per layer (non-zero)
	hnswM0    = 32 // links per node at layer 0
	hnswEfC   = 200
	hnswEfMin = 64
)

type hnswNode struct {
	id    string
	vec   []float32
	level int
	links [][]string // links[l] = neighbor ids at layer l
}

type HNSW struct {
	mu       sync.RWMutex
	dims     int
	nodes    map[string]*hnswNode
	tomb     map[string]bool
	entry    string
	maxLevel int
	rng      *rand.Rand
}

func NewHNSW(dims int) *HNSW {
	return &HNSW{
		dims:  dims,
		nodes: map[string]*hnswNode{},
		tomb:  map[string]bool{},
		rng:   rand.New(rand.NewSource(rand.Int63())),
	}
}

// dist — cosine distance in [0,2]; lower = more similar.
func (h *HNSW) dist(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	return 1 - dot/(math.Sqrt(na)*math.Sqrt(nb)+1e-8)
}

// randomLevel — layer of a new node; P(level = l) = (1/M)^l.
func randomLevel(rng *rand.Rand) int {
	return int(math.Floor(-math.Log(rng.Float64()) * (1 / math.Log(float64(hnswM)))))
}

// Insert — adds or replaces a node (replace = tombstone old + fresh insert).
func (h *HNSW) Insert(id string, vec []float32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.insertLocked(id, vec)
}

func (h *HNSW) insertLocked(id string, vec []float32) {
	if old, ok := h.nodes[id]; ok {
		h.tomb[id] = true
		_ = old // replaced below; tombstone filters stale links
	}
	lvl := randomLevel(h.rng)
	// Replacing the entry node with a lower-level draw would break the
	// zoom-in invariant (entry.level == maxLevel) and panic on cur.links[l].
	// Keep the fresh node at least at the current maxLevel in that case.
	if id == h.entry && lvl < h.maxLevel {
		lvl = h.maxLevel
	}
	n := &hnswNode{id: id, vec: vec, level: lvl, links: make([][]string, lvl+1)}
	h.nodes[id] = n
	delete(h.tomb, id)

	if h.entry == "" {
		h.entry = id
		h.maxLevel = n.level
		return
	}

	cur := h.nodes[h.entry]
	curDist := h.dist(vec, cur.vec)

	// Zoom-in: greedy descent through layers above the node's level.
	for l := h.maxLevel; l > n.level; l-- {
		changed := true
		for changed {
			changed = false
			for _, nb := range cur.links[l] {
				nn := h.nodes[nb]
				if nn == nil {
					continue
				}
				d := h.dist(vec, nn.vec)
				if d < curDist {
					curDist = d
					cur = nn
					changed = true
				}
			}
		}
	}

	// Connect at each layer from min(level, maxLevel) down to 0.
	for l := min(n.level, h.maxLevel); l >= 0; l-- {
		cands := h.searchLayerLocked(cur, vec, hnswEfC, l)
		mMax := hnswM0
		if l > 0 {
			mMax = hnswM
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].dist < cands[j].dist })
		// Standard HNSW neighbor-selection heuristic: keep a candidate only
		// if it is closer to the query than to any already-selected neighbor
		// (diversity). Improves recall on clustered data.
		var selected []cand
		for _, c := range cands {
			if len(selected) >= mMax {
				break
			}
			diverse := true
			for _, s := range selected {
				if h.dist(h.nodes[c.id].vec, h.nodes[s.id].vec) < c.dist {
					diverse = false
					break
				}
			}
			if diverse {
				selected = append(selected, c)
			}
		}
		n.links[l] = make([]string, 0, len(selected))
		for _, c := range selected {
			n.links[l] = append(n.links[l], c.id)
			cn := h.nodes[c.id]
			cn.links[l] = append(cn.links[l], id)
			// Prune the neighbor's link list if it overflowed.
			if len(cn.links[l]) > mMax {
				cls := make([]cand, 0, len(cn.links[l]))
				for _, nb := range cn.links[l] {
					nn := h.nodes[nb]
					if nn == nil {
						continue
					}
					cls = append(cls, cand{id: nb, dist: h.dist(cn.vec, nn.vec)})
				}
				sort.Slice(cls, func(i, j int) bool { return cls[i].dist < cls[j].dist })
				keep := cls[:mMax]
				cn.links[l] = cn.links[l][:0]
				for _, k := range keep {
					cn.links[l] = append(cn.links[l], k.id)
				}
			}
		}
		if len(cands) > 0 {
			cur = h.nodes[cands[0].id]
		}
	}
	if n.level > h.maxLevel {
		h.maxLevel = n.level
		h.entry = id
	}
}

type cand struct {
	id   string
	dist float64
}

// candHeap — max-heap by distance (worst on top) for the result set.
type candHeap []cand

func (c candHeap) Len() int           { return len(c) }
func (c candHeap) Less(i, j int) bool { return c[i].dist > c[j].dist }
func (c candHeap) Swap(i, j int)      { c[i], c[j] = c[j], c[i] }
func (c *candHeap) Push(x any)        { *c = append(*c, x.(cand)) }
func (c *candHeap) Pop() any {
	old := *c
	n := len(old)
	x := old[n-1]
	*c = old[:n-1]
	return x
}

// candMinHeap — min-heap by distance for the frontier.
type candMinHeap []cand

func (c candMinHeap) Len() int           { return len(c) }
func (c candMinHeap) Less(i, j int) bool { return c[i].dist < c[j].dist }
func (c candMinHeap) Swap(i, j int)      { c[i], c[j] = c[j], c[i] }
func (c *candMinHeap) Push(x any)        { *c = append(*c, x.(cand)) }
func (c *candMinHeap) Pop() any {
	old := *c
	n := len(old)
	x := old[n-1]
	*c = old[:n-1]
	return x
}

// searchLayerLocked — best-first beam search at one layer (caller holds lock).
func (h *HNSW) searchLayerLocked(ep *hnswNode, q []float32, ef int, layer int) []cand {
	visited := map[string]bool{ep.id: true}
	frontier := &candMinHeap{{id: ep.id, dist: h.dist(q, ep.vec)}}
	results := &candHeap{{id: ep.id, dist: h.dist(q, ep.vec)}}
	heap.Init(frontier)
	heap.Init(results)

	for frontier.Len() > 0 {
		cur := heap.Pop(frontier).(cand)
		if cur.dist > (*results)[0].dist {
			break
		}
		cn := h.nodes[cur.id]
		if cn == nil || layer >= len(cn.links) {
			continue
		}
		for _, nb := range cn.links[layer] {
			if visited[nb] {
				continue
			}
			visited[nb] = true
			nn := h.nodes[nb]
			if nn == nil {
				continue
			}
			d := h.dist(q, nn.vec)
			if results.Len() < ef || d < (*results)[0].dist {
				heap.Push(frontier, cand{id: nb, dist: d})
				heap.Push(results, cand{id: nb, dist: d})
				if results.Len() > ef {
					heap.Pop(results)
				}
			}
		}
	}
	out := make([]cand, 0, results.Len())
	for results.Len() > 0 {
		out = append(out, heap.Pop(results).(cand))
	}
	// reverse → ascending distance
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// efFor — beam width for a query: wider in high dimensions (cosine distance
// concentrates, the greedy descent needs more exploration). Measured on
// random 384d data: ef=64 → recall@10 0.90; ef=200 → 1.00.
func efFor(dims, k int) int {
	ef := hnswEfMin
	if w := dims / 2; w > ef {
		ef = w
	}
	if w := 4 * k; w > ef {
		ef = w
	}
	if ef > 200 {
		ef = 200
	}
	return ef
}

// Search — returns up to k (id, cosine-distance) pairs, ascending distance.
// ef (beam width) defaults to efFor(dims, k); larger = better recall, slower.
func (h *HNSW) Search(q []float32, k, ef int) []cand {
	if ef <= 0 {
		ef = efFor(len(q), k)
	}
	if ef < k {
		ef = k
	}
	if ef < hnswEfMin {
		ef = hnswEfMin
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.entry == "" {
		return nil
	}
	ep := h.nodes[h.entry]
	curDist := h.dist(q, ep.vec)

	// Greedy descent to layer 1.
	for l := h.maxLevel; l >= 1; l-- {
		changed := true
		for changed {
			changed = false
			if l >= len(ep.links) {
				break
			}
			for _, nb := range ep.links[l] {
				nn := h.nodes[nb]
				if nn == nil {
					continue
				}
				d := h.dist(q, nn.vec)
				if d < curDist {
					curDist = d
					ep = nn
					changed = true
				}
			}
		}
	}

	// Beam search at layer 0.
	cands := h.searchLayerLocked(ep, q, ef, 0)
	out := make([]cand, 0, k)
	for _, c := range cands {
		if h.tomb[c.id] {
			continue
		}
		out = append(out, c)
		if len(out) == k {
			break
		}
	}
	return out
}

// Delete — tombstones a node (graph links stay; queries filter it).
func (h *HNSW) Delete(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tomb[id] = true
	delete(h.nodes, id)
	if h.entry == id {
		h.entry = ""
		h.maxLevel = 0
		for nid, n := range h.nodes {
			if h.tomb[nid] {
				continue
			}
			if n.level > h.maxLevel {
				h.maxLevel = n.level
				h.entry = nid
			}
		}
	}
}

// Len — live (non-tombstoned) node count.
func (h *HNSW) Len() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	n := 0
	for id := range h.nodes {
		if !h.tomb[id] {
			n++
		}
	}
	return n
}
