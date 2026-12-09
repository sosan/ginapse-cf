// Package mcp — tool dispatch (server.ts `dispatch`). Args arrive zod-parsed:
// defaults applied, unknown keys stripped. Core calls use the same
// string/object forms as the TS switch.
package mcp

import (
	"encoding/json"
	"fmt"
	"ginapse-go/internal/core"
	"os"
)

// toolError — carries the value of JS `String(err)` for core-thrown errors
// (e.g. `Error: Unhandled tool: mem_export` → wire text "Error: Error: ...").
type toolError struct{ msg string }

func (e *toolError) Error() string { return e.msg }

func throwJS(inner string) error { return &toolError{msg: "Error: " + inner} }

// Dispatch — maps tool name → core method with the exact same call shapes as
// server.ts.
func Dispatch(c *core.GinapseCore, name string, a map[string]any) (any, error) {
	switch name {
	// ── Write ────────────────────────────────
	case "mem_save":
		return c.MemSave(memSaveInput(a))

	case "mem_update":
		return c.MemUpdate(core.MemUpdateInput{
			ID:       str(a, "id"),
			Title:    strPtr(a, "title"),
			Content:  strPtr(a, "content"),
			Verbatim: strPtr(a, "verbatim"),
			Type:     strPtr(a, "type"),
		})

	case "mem_delete":
		if err := c.MemDelete(str(a, "id"), boolean(a, "hard", false)); err != nil {
			return nil, err
		}
		return nil, nil

	// ── Read — progressive disclosure ────────
	case "mem_search":
		return c.MemSearch(core.MemSearchInput{
			Query:         str(a, "query"),
			Project:       projPtr(a),
			Types:         strs(a, "types"),
			Limit:         int64(fnum(a, "limit", 10)),
			Scope:         str(a, "scope"),
			ExpandEpisode: boolean(a, "expand_episode", true),
			Detail:        str(a, "detail"),
			Room:          strPtr(a, "room"), // v0.7
			Agent:         strPtr(a, "agent"),
			TopicKey:      strPtr(a, "topic_key"),
		})

	case "mem_ingest_document":
		return c.IngestDocument(core.IngestDocumentInput{
			Title:     str(a, "title"),
			Content:   str(a, "content"),
			Project:   str(a, "project"),
			Scope:     str(a, "scope"),
			Privacy:   str(a, "privacy"),
			Room:      strPtr(a, "room"),
			TopicKey:  strPtr(a, "topic_key"),
			ChunkSize: int(fnum(a, "chunk_size", 800)),
			Overlap:   int(fnum(a, "overlap", 120)),
		})

	case "mem_sync_export":
		return c.ExportProject(str(a, "project"), str(a, "dir"))

	case "mem_sync_import":
		return c.ImportProject(str(a, "dir"), str(a, "project"))

	case "mem_merge_project":
		return c.MergeProject(str(a, "from"), str(a, "to"))

	case "mem_replace":
		return c.MemReplace(core.MemReplaceInput{
			ID: str(a, "id"), Title: str(a, "title"), Content: str(a, "content"),
			Type:     core.ObsType(str(a, "type")),
			Scope:    str(a, "scope"),
			Privacy:  core.PrivacyLevel(str(a, "privacy")),
			Verbatim: strPtr(a, "verbatim"),
			TopicKey: strPtr(a, "topic_key"),
		})

	case "mem_evaluate":
		var cases []core.EvalCase
		if err := json.Unmarshal([]byte(str(a, "cases")), &cases); err != nil {
			return nil, fmt.Errorf("mem_evaluate: cases debe ser JSON válido: %w", err)
		}
		return c.EvaluateRetrieval(cases, int(fnum(a, "k", 10)))

	case "mem_get_observation":
		return c.MemGetObservation(str(a, "id"))

	case "mem_timeline":
		return c.MemTimeline(str(a, "observation_id"))

	case "mem_context":
		return c.MemContext(str(a, "project"), int64(fnum(a, "limit", 20)), true)

	// ── Session lifecycle ────────────────────
	case "mem_session_start":
		return c.MemSessionStart(str(a, "project"), strPtr(a, "agent"))

	case "mem_session_end":
		if err := c.MemSessionEnd(str(a, "session_id")); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "mem_session_summary":
		return c.MemSessionSummary(core.MemSessionSummaryInput{
			SessionID:    str(a, "session_id"),
			Project:      str(a, "project"),
			Goal:         strPtr(a, "goal"),
			Discoveries:  strPtr(a, "discoveries"),
			Accomplished: strPtr(a, "accomplished"),
			NextSteps:    strPtr(a, "next_steps"),
			Files:        strPtr(a, "files"),
			Summary:      strPtr(a, "summary"),
		})

	// ── Topic & hygiene ──────────────────────
	case "mem_suggest_topic_key":
		key, err := c.MemSuggestTopicKey(core.ObsType(str(a, "type")), str(a, "title"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"topic_key": key}, nil

	// ── Conflict resolution ──────────────────
	case "mem_judge":
		if err := c.MemJudge(core.MemJudgeInput{
			WinnerID:     str(a, "winner_id"),
			LoserID:      str(a, "loser_id"),
			Reason:       str(a, "reason"),
			RelationType: "supersedes", // zod strips → core default
		}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "mem_compare":
		return c.MemCompare(str(a, "id_a"), str(a, "id_b"))

	// ── Graph traversal ──────────────────────
	case "mem_related":
		return c.MemRelated(str(a, "id"), core.GraphRelatedOpts{
			MaxDepth:    int64(fnum(a, "max_depth", 2)),
			MinStrength: fnum(a, "min_strength", 0.2),
		})

	// ── Passive capture ──────────────────────
	case "mem_capture_passive":
		return c.MemCapturePassive(
			str(a, "title"), str(a, "text"),
			strPtr(a, "verbatim"), strPtr(a, "type"),
			str(a, "project"), str(a, "session_id"),
		)

	// ── Project detection ────────────────────
	case "mem_current_project":
		return c.MemCurrentProject(str(a, "cwd"))

	// ── Observability ────────────────────────
	case "mem_stats":
		p := projPtr(a)
		return c.MemStats(p)

	case "mem_doctor":
		return c.MemDoctor(str(a, "project"))

	// ── Admin ────────────────────────────────
	case "mem_save_prompt":
		// GinapseCore has no mem_save_prompt — fallback mem_save, exactly as
		// TS (which tolerates the extra capture_prompt key).
		if _, err := c.MemSave(core.MemSaveInput{
			Title:     "Prompt context",
			Type:      "discovery",
			Content:   str(a, "prompt_context"),
			Project:   str(a, "project"),
			SessionID: str(a, "session_id"),
		}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "mem_merge_projects":
		variants, _ := a["variants"].([]string)
		return c.MemMergeProjects(variants, str(a, "canonical"))

	// ── v0.7 — ginapse:// URIs + OpenViking-inspired navigation ──
	case "mem_resolve_uri":
		return c.MemResolveURI(str(a, "uri"))

	case "mem_room_overview":
		return c.MemRoomOverview(str(a, "project"), strPtr(a, "room"), str(a, "detail"))

	case "mem_search_planned":
		return c.MemSearchPlanned(core.MemSearchInput{
			Query:         str(a, "query"),
			Project:       projPtr(a),
			Types:         strs(a, "types"),
			Limit:         int64(fnum(a, "limit", 10)),
			Scope:         str(a, "scope"),
			ExpandEpisode: false, // planned search is always flat
			Detail:        str(a, "detail"),
			Room:          strPtr(a, "room"),
		})

	case "mem_session_export":
		return c.MemSessionExport(str(a, "session_id"))

	// ── v0.3 — Episodic memory ───────────────
	case "mem_beliefs":
		return c.MemBeliefs(str(a, "project"), fnum(a, "min_confidence", 0.5))

	case "mem_belief_get":
		return c.MemBeliefGet(str(a, "id"))

	case "mem_consolidate":
		// since is passed through when provided (mem_consolidate(a.project, a.since))
		return c.MemConsolidate(str(a, "project"), int64Ptr(a, "since"))

	case "mem_export", "mem_import", "mem_link", "mem_unlink", "mem_relations", "mem_graph_expand":
		// Registered but NOT handled in server.ts → throw → doubled error
		// prefix (~ "Error: Error: Unhandled tool: mem_export").
		return nil, throwJS("Unhandled tool: " + name)

	default:
		return nil, throwJS("Unhandled tool: " + name)
	}
}

// ─────────────────────────────────────────────
// Parsed-arg accessors (args are zod-parsed: defaults pre-applied)
// ─────────────────────────────────────────────

func str(a map[string]any, k string) string {
	if v, ok := a[k].(string); ok {
		return v
	}
	return ""
}

// projPtr — Fase 12/25: project vacío → auto-detect por cwd (GINAPSE_PROJECT,
// git remote, basename).
func projPtr(a map[string]any) *string {
	if v := strPtr(a, "project"); v != nil {
		return v
	}
	cwd, _ := os.Getwd()
	p := core.DetectProject(cwd)
	return &p
}

func strPtr(a map[string]any, k string) *string {
	if v, ok := a[k].(string); ok {
		s := v
		return &s
	}
	return nil
}

func strs(a map[string]any, k string) []string {
	if v, ok := a[k].([]string); ok {
		return v
	}
	// mem_merge_projects passthrough of raw arrays is not exercised.
	return nil
}

func boolean(a map[string]any, k string, def bool) bool {
	if v, ok := a[k].(bool); ok {
		return v
	}
	return def
}

func fnum(a map[string]any, k string, def float64) float64 {
	if v, ok := a[k].(float64); ok {
		return v
	}
	return def
}

func int64Ptr(a map[string]any, k string) *int64 {
	if v, ok := a[k].(float64); ok {
		i := int64(v)
		return &i
	}
	return nil
}

// memSaveInput — map → core.MemSaveInput (zod defaults already applied).
func memSaveInput(a map[string]any) core.MemSaveInput {
	return core.MemSaveInput{
		Title:         str(a, "title"),
		Type:          core.ObsType(str(a, "type")),
		Content:       str(a, "content"),
		Verbatim:      strPtr(a, "verbatim"),
		TopicKey:      strPtr(a, "topic_key"),
		Scope:         str(a, "scope"),
		Project:       str(a, "project"),
		SessionID:     str(a, "session_id"),
		Agent:         strPtr(a, "agent"),
		PromptContext: strPtr(a, "prompt_context"),
		Privacy:       core.PrivacyLevel(str(a, "privacy")),
		CapturePrompt: boolean(a, "capture_prompt", true),
	}
}
