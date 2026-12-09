package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Fase 12 — parent-child chunking with citations (Dify-style knowledge ingest).

type IngestDocumentInput struct {
	Title     string  `json:"title"`
	Content   string  `json:"content"`
	Project   string  `json:"project"`
	Scope     string  `json:"scope"`   // default "project"
	Privacy   string  `json:"privacy"` // default "local"
	Room      *string `json:"room,omitempty"`
	TopicKey  *string `json:"topic_key,omitempty"`
	ChunkSize int     `json:"chunk_size"` // chars, default 800
	Overlap   int     `json:"overlap"`    // chars, default 120
}

type IngestDocumentResult struct {
	ParentID string   `json:"parent_id"`
	Chunks   int      `json:"chunks"`
	ChunkIDs []string `json:"chunk_ids"`
}

// IngestDocument — splits content into overlapping chunks, saves the parent
// observation (full document) plus one child observation per chunk with
// ParentID set. Retrieval that hits a chunk reports the parent as a citation.
func (c *GinapseCore) IngestDocument(in IngestDocumentInput) (IngestDocumentResult, error) {
	if strings.TrimSpace(in.Content) == "" {
		return IngestDocumentResult{}, fmt.Errorf("content vacío")
	}
	if in.ChunkSize <= 0 {
		in.ChunkSize = 800
	}
	if in.Overlap < 0 || in.Overlap >= in.ChunkSize {
		in.Overlap = 120
		if in.Overlap >= in.ChunkSize {
			in.Overlap = in.ChunkSize / 6
		}
	}
	if in.Scope == "" {
		in.Scope = "project"
	}
	if in.Privacy == "" {
		in.Privacy = "local"
	}
	now := timeNowMs()
	parentID := "doc-" + hashStr(in.Project + "|" + in.Title)[:16]
	parent := Observation{
		ID: parentID, Title: in.Title, Type: ObsDiscovery, Content: in.Content,
		Scope: in.Scope, Project: in.Project, Room: in.Room, TopicKey: in.TopicKey,
		Privacy: in.Privacy, ContentHash: hashStr(in.Content), Strength: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := c.store.Save(parent); err != nil {
		return IngestDocumentResult{}, err
	}
	// Embed parent at room level so the document itself is retrievable.
	if embs, err := c.embedder.Embed(&parent); err == nil && embs.Room != nil {
		_ = c.vectors.Insert(parentID, EmbeddingMap{Room: embs.Room})
	}

	chunks := splitChunks(in.Content, in.ChunkSize, in.Overlap)
	out := IngestDocumentResult{ParentID: parentID, Chunks: len(chunks)}
	for i, ch := range chunks {
		cid := fmt.Sprintf("%s#c%d", parentID, i)
		obs := Observation{
			ID: cid, Title: fmt.Sprintf("%s — chunk %d/%d", in.Title, i+1, len(chunks)),
			Type: ObsDiscovery, Content: ch, Scope: in.Scope, Project: in.Project,
			Room: in.Room, TopicKey: in.TopicKey, Privacy: in.Privacy,
			ParentID: &parentID, ContentHash: hashStr(ch), Strength: 1,
			CreatedAt: now, UpdatedAt: now,
		}
		if _, err := c.store.Save(obs); err != nil {
			return IngestDocumentResult{}, err
		}
		if embs, err := c.embedder.Embed(&obs); err == nil && embs.Drawer != nil {
			_ = c.vectors.Insert(cid, EmbeddingMap{Drawer: embs.Drawer})
		}
		out.ChunkIDs = append(out.ChunkIDs, cid)
	}
	return out, nil
}

// splitChunks — paragraph-aware split: accumulate paragraphs until chunkSize,
// then start a new chunk carrying the last `overlap` chars as context.
func splitChunks(content string, size, overlap int) []string {
	paras := strings.Split(content, "\n")
	var chunks []string
	var cur strings.Builder
	flush := func() {
		if c := strings.TrimSpace(cur.String()); c != "" {
			chunks = append(chunks, c)
		}
		cur.Reset()
	}
	for _, p := range paras {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		for len(p) > size { // párrafo largo: ventana con overlap
			if cur.Len() > 0 {
				flush()
			}
			chunks = append(chunks, p[:size])
			p = p[size-overlap:]
		}
		if cur.Len()+len(p)+1 > size && cur.Len() > 0 {
			flush()
			prev := chunks[len(chunks)-1]
			if overlap > 0 && len(prev) > overlap {
				cur.WriteString(prev[len(prev)-overlap:])
				cur.WriteString("\n")
			}
		}
		if cur.Len() > 0 {
			cur.WriteString("\n")
		}
		cur.WriteString(p)
	}
	flush()
	if len(chunks) == 0 {
		chunks = []string{strings.TrimSpace(content)}
	}
	return chunks
}

func hashStr(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
