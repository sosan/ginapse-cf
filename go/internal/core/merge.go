package core

// Fase 25 — ports de PRs de Engram:
//   #1113 feat(server): project merge  → MergeProject
//   #1342 feat(memory): atomic observation replacements → MemReplace

import "fmt"

// MergeProject — mueve todas las observaciones de `from` a `to`.
// Dedup por HashObservation: si el destino ya tiene el mismo contenido, la
// observación origen queda archivada (no se pierde, no se duplica).
func (c *GinapseCore) MergeProject(from, to string) (map[string]any, error) {
	if from == "" || to == "" {
		return nil, fmt.Errorf("merge: from y to son obligatorios")
	}
	if from == to {
		return nil, fmt.Errorf("merge: from == to (%q)", from)
	}
	obs, err := c.store.GetAll(from, 1_000_000)
	if err != nil {
		return nil, err
	}
	now := timeNowMs()
	moved, dupArchived := 0, 0
	for _, o := range obs {
		if o.DeletedAt != nil {
			continue
		}
		h := o.ContentHash
		if h == "" {
			h = HashObservation(o.Title, o.Type, o.Content, o.Scope)
		}
		if _, ok, _ := c.store.FindByHash(h, to, 0); ok {
			// ya existe en destino: archivar la origen (queda superseded por contenido)
			if err := c.store.Archive(o.ID); err != nil {
				return nil, err
			}
			dupArchived++
			continue
		}
		if err := c.store.Update(o.ID, map[string]any{"project": to, "updated_at": now}); err != nil {
			return nil, err
		}
		moved++
	}
	return map[string]any{
		"from": from, "to": to, "moved": moved, "duplicates_archived": dupArchived,
	}, nil
}

// MemReplace — reemplazo atómico de una observación (Engram PR #1342):
// crea la nueva revisión con ID derivado, marca la anterior superseded_by,
// y re-embbe. El store es single-connection (SQLite) → la secuencia es atómica
// respecto a otros escritores.
type MemReplaceInput struct {
	ID       string
	Title    string
	Type     ObsType
	Content  string
	Verbatim *string
	TopicKey *string
	Scope    string
	Privacy  PrivacyLevel
}

// MemReplace — reemplaza la observación `input.ID` por una nueva revisión.
func (c *GinapseCore) MemReplace(input MemReplaceInput) (SaveResult, error) {
	old, ok, err := c.store.GetByID(input.ID)
	if err != nil {
		return SaveResult{}, err
	}
	if !ok {
		return SaveResult{}, fmt.Errorf("mem_replace: observación %q no existe", input.ID)
	}
	now := timeNowMs()
	newID := fmt.Sprintf("%s-r%d", old.ID, old.RevisionCnt+1)
	hash := HashObservation(input.Title, input.Type, input.Content, orDefault(input.Scope, old.Scope))
	typ := input.Type
	if typ == "" {
		typ = old.Type
	}
	rev := Observation{
		ID: newID, Title: input.Title, Type: typ, Content: input.Content,
		Verbatim: input.Verbatim, TopicKey: input.TopicKey,
		Scope: orDefault(input.Scope, old.Scope), Project: old.Project, Room: old.Room,
		SessionID: old.SessionID, Agent: old.Agent, Privacy: orDefault(string(input.Privacy), old.Privacy),
		ContentHash: hash, Strength: old.Strength, AccessCount: old.AccessCount,
		LastAccessed: now, RevisionCnt: old.RevisionCnt + 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := c.store.Save(rev); err != nil {
		return SaveResult{}, err
	}
	if err := c.store.MarkSuperseded(old.ID, newID); err != nil {
		return SaveResult{}, err
	}
	// re-embed de la nueva revisión
	c.scheduler.Schedule(func() error {
		embedObs := rev
		embedObs.Content = StripPrivate(rev.Content)
		embedObs.Verbatim = nil
		embs, err := c.embedder.Embed(&embedObs)
		if err != nil {
			return err
		}
		return c.vectors.Insert(newID, embs)
	})
	return SaveResult{ID: newID, Status: "replaced"}, nil
}
