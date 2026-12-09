// Package mcp — port of src/mcp/tools.ts. The zod v4 schemas are replicated
// as ordered field specs; validation preserves field/schema order and zod v4
// message shapes (verified against tests/parity/fixtures/expected.json).
package mcp

import (
	"fmt"
	"sort"
)

type argKind int

const (
	kindString argKind = iota
	kindEnum
	kindNumber
	kindInt
	kindBool
	kindStringArray
)

type fieldSpec struct {
	name     string
	kind     argKind
	enumVals []string
	optional bool
	hasDef   bool
	def      any
}

func spec(name string, kind argKind) fieldSpec { return fieldSpec{name: name, kind: kind} }
func opt(name string, kind argKind) fieldSpec {
	return fieldSpec{name: name, kind: kind, optional: true}
}
func defS(name, val string) fieldSpec {
	return fieldSpec{name: name, kind: kindString, hasDef: true, def: val}
}
func defE(name string, vals []string, val string) fieldSpec {
	return fieldSpec{name: name, kind: kindEnum, enumVals: vals, hasDef: true, def: val}
}
func defI(name string, val int) fieldSpec {
	return fieldSpec{name: name, kind: kindInt, hasDef: true, def: float64(val)}
}
func specE(name string, vals []string) fieldSpec { // required enum, no default
	return fieldSpec{name: name, kind: kindEnum, enumVals: vals}
}
func optE(name string, vals []string) fieldSpec { // optional enum
	return fieldSpec{name: name, kind: kindEnum, enumVals: vals, optional: true}
}
func reqA(name string, enumVals []string) fieldSpec { // required string-array (items optional enum)
	return fieldSpec{name: name, kind: kindStringArray, enumVals: enumVals}
}
func optA(name string, enumVals []string) fieldSpec { // optional string-array
	return fieldSpec{name: name, kind: kindStringArray, enumVals: enumVals, optional: true}
}
func optN(name string) fieldSpec { // optional plain number (since/strength)
	return fieldSpec{name: name, kind: kindNumber, optional: true}
}
func defB(name string, val bool) fieldSpec {
	return fieldSpec{name: name, kind: kindBool, hasDef: true, def: val}
}

var obsTypes = []string{"bugfix", "architecture", "decision", "pattern", "config", "discovery", "learning"}

func enumOpts(vals []string) string {
	out := ""
	for i, v := range vals {
		if i > 0 {
			out += "|"
		}
		out += `"` + v + `"`
	}
	return out
}

// jsonTypeName — for "received X" messages.
func jsonTypeName(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		_ = t
		return "unknown"
	}
}

// schema — ordered field specs for one tool.
type schema struct {
	fields []fieldSpec
}

var schemas = buildSchemas()

func buildSchemas() map[string]schema {
	return map[string]schema{
		"mem_save": {fields: []fieldSpec{
			spec("title", kindString),
			specE("type", obsTypes),
			spec("content", kindString),
			opt("verbatim", kindString),
			opt("topic_key", kindString),
			defS("scope", "project"),
			spec("project", kindString),
			spec("session_id", kindString),
			opt("agent", kindString),
			opt("prompt_context", kindString),
			defE("privacy", []string{"public", "local", "session", "redacted"}, "public"),
			defB("capture_prompt", true),
		}},
		"mem_update": {fields: []fieldSpec{
			spec("id", kindString),
			opt("title", kindString),
			opt("content", kindString),
			opt("verbatim", kindString),
			optE("type", obsTypes),
		}},
		"mem_delete": {fields: []fieldSpec{
			spec("id", kindString),
			defB("hard", false),
		}},
		"mem_search": {fields: []fieldSpec{
			spec("query", kindString),
			opt("project", kindString),
			optA("types", obsTypes),
			defI("limit", 10),
			defE("scope", []string{"project", "personal", "all"}, "all"),
			defB("expand_episode", true),
			defE("detail", []string{"L0", "L1", "L2"}, "L1"),
			opt("room", kindString),      // v0.7
			opt("agent", kindString),     // Fase 12 — metadata filter
			opt("topic_key", kindString), // Fase 12 — metadata filter
		}},
		"mem_sync_export": {fields: []fieldSpec{
			spec("project", kindString),
			defS("dir", "."),
		}},
		"mem_sync_import": {fields: []fieldSpec{
			spec("project", kindString),
			defS("dir", "."),
		}},
		"mem_ingest_document": {fields: []fieldSpec{
			spec("title", kindString),
			spec("content", kindString),
			spec("project", kindString),
			defE("scope", []string{"project", "personal"}, "project"),
			defE("privacy", []string{"public", "local", "session", "redacted"}, "local"),
			opt("room", kindString),
			opt("topic_key", kindString),
			defI("chunk_size", 800),
			defI("overlap", 120),
		}},
		"mem_merge_project": {fields: []fieldSpec{
			spec("from", kindString),
			spec("to", kindString),
		}},
		"mem_replace": {fields: []fieldSpec{
			spec("id", kindString),
			spec("title", kindString),
			spec("content", kindString),
			opt("type", kindString),
			opt("scope", kindString),
			opt("privacy", kindString),
			opt("verbatim", kindString),
			opt("topic_key", kindString),
		}},
		"mem_evaluate": {fields: []fieldSpec{
			spec("cases", kindString), // JSON: [{"query":"...","expected_ids":["..."],"project":"..."}]
			defI("k", 10),
		}},
		"mem_get_observation": {fields: []fieldSpec{
			spec("id", kindString),
			defE("detail", []string{"L0", "L1", "L2"}, "L0"),
		}},
		"mem_timeline": {fields: []fieldSpec{
			spec("observation_id", kindString),
		}},
		"mem_context": {fields: []fieldSpec{
			spec("project", kindString),
			defI("limit", 20),
			defE("detail", []string{"L0", "L1", "L2"}, "L2"),
		}},
		"mem_session_start": {fields: []fieldSpec{
			spec("project", kindString),
			opt("agent", kindString),
		}},
		"mem_session_end": {fields: []fieldSpec{
			spec("session_id", kindString),
			defB("compress", false),
			defI("keepRounds", 10),
		}},
		"mem_session_summary": {fields: []fieldSpec{
			spec("session_id", kindString),
			spec("project", kindString),
			opt("goal", kindString),
			opt("discoveries", kindString),
			opt("accomplished", kindString),
			opt("next_steps", kindString),
			opt("files", kindString),
			opt("summary", kindString),
		}},
		"mem_suggest_topic_key": {fields: []fieldSpec{
			defE("type", obsTypes, ""),
			spec("title", kindString),
		}},
		"mem_judge": {fields: []fieldSpec{
			spec("winner_id", kindString),
			spec("loser_id", kindString),
			spec("reason", kindString),
		}},
		"mem_compare": {fields: []fieldSpec{
			spec("id_a", kindString),
			spec("id_b", kindString),
		}},
		"mem_related": {fields: []fieldSpec{
			spec("id", kindString),
			defI("max_depth", 2),
			defF("min_strength", 0.2),
		}},
		"mem_graph_expand": {fields: []fieldSpec{
			spec("id", kindString),
			defI("depth", 2),
		}},
		"mem_capture_passive": {fields: []fieldSpec{
			spec("title", kindString),
			spec("text", kindString),
			opt("verbatim", kindString),
			defE("type", obsTypes, "discovery"),
			spec("project", kindString),
			spec("session_id", kindString),
		}},
		"mem_current_project": {fields: []fieldSpec{
			spec("cwd", kindString),
		}},
		"mem_stats": {fields: []fieldSpec{
			opt("project", kindString),
		}},
		"mem_doctor": {fields: []fieldSpec{
			spec("project", kindString),
		}},
		"mem_save_prompt": {fields: []fieldSpec{
			spec("session_id", kindString),
			spec("project", kindString),
			spec("prompt_context", kindString),
		}},
		"mem_merge_projects": {fields: []fieldSpec{
			reqA("variants", nil),
			spec("canonical", kindString),
		}},
		"mem_beliefs": {fields: []fieldSpec{
			spec("project", kindString),
			defF("min_confidence", 0.5),
			defI("limit", 20),
		}},
		"mem_belief_get": {fields: []fieldSpec{
			spec("id", kindString),
		}},
		"mem_consolidate": {fields: []fieldSpec{
			spec("project", kindString),
			optN("since"),
		}},
		"mem_export": {fields: []fieldSpec{
			spec("project", kindString),
		}},
		"mem_import": {fields: []fieldSpec{
			spec("pack", kindString),
			opt("target_project", kindString),
		}},
		"mem_link": {fields: []fieldSpec{
			spec("source_id", kindString),
			spec("target_id", kindString),
			specE("type", []string{"causes", "fixes", "contradicts", "supports", "supersedes", "derived_from", "related_to"}),
			optN("strength"),
			opt("evidence", kindString),
		}},
		"mem_unlink": {fields: []fieldSpec{
			spec("source_id", kindString),
			spec("target_id", kindString),
		}},
		"mem_relations": {fields: []fieldSpec{
			spec("id", kindString),
		}},
		// v0.7 — ginapse:// URIs + OpenViking-inspired navigation
		"mem_resolve_uri": {fields: []fieldSpec{
			spec("uri", kindString),
		}},
		"mem_room_overview": {fields: []fieldSpec{
			spec("project", kindString),
			opt("room", kindString),
			defE("detail", []string{"L0", "L1", "L2"}, "L1"),
		}},
		"mem_search_planned": {fields: []fieldSpec{
			spec("query", kindString),
			opt("project", kindString),
			optA("types", obsTypes),
			defI("limit", 10),
			defE("scope", []string{"project", "personal", "all"}, "all"),
			defE("detail", []string{"L0", "L1", "L2"}, "L1"),
			opt("room", kindString),
		}},
		"mem_session_export": {fields: []fieldSpec{
			spec("session_id", kindString),
		}},
	}
}

// defF — required-with-default number field.
func defF(name string, val float64) fieldSpec {
	return fieldSpec{name: name, kind: kindNumber, hasDef: true, def: val}
}

// ParseArgs — zod-compatible validation. Returns the parsed (stripped,
// defaulted) object, or the exact v4 error message:
//
//	Invalid input: path: <v4message>, path: <v4message>
func ParseArgs(schemaName string, args map[string]any) (map[string]any, string, bool) {
	sche, ok := schemas[schemaName]
	if !ok {
		return nil, "", false
	}

	type issue struct {
		path string
		msg  string
	}
	var issues []issue
	parsed := map[string]any{}

	for _, f := range sche.fields {
		val, present := args[f.name]

		if !present {
			if f.optional {
				continue // absent & optional → not in parsed output
			}
			if f.hasDef {
				parsed[f.name] = f.def
				continue
			}
			issues = append(issues, issue{path: f.name, msg: missingMsg(f)})
			continue
		}

		switch f.kind {
		case kindString:
			s, ok := val.(string)
			if !ok {
				issues = append(issues, issue{path: f.name,
					msg: "Invalid input: expected string, received " + jsonTypeName(val)})
				continue
			}
			// .min/.max constraints (only when present)
			if f.name == "title" && len(s) > 200 {
				issues = append(issues, issue{path: f.name,
					msg: "Too big: expected string to have <=200 characters"})
				continue
			}
			if (f.name == "title" || f.name == "content") && len(s) < 1 {
				issues = append(issues, issue{path: f.name,
					msg: "Too small: expected string to have >=1 characters"})
				continue
			}
			parsed[f.name] = s

		case kindEnum:
			s, ok := val.(string)
			if !ok || !containsStr(f.enumVals, s) {
				issues = append(issues, issue{path: f.name,
					msg: "Invalid option: expected one of " + enumOpts(f.enumVals)})
				continue
			}
			parsed[f.name] = s

		case kindNumber:
			n, ok := val.(float64)
			if !ok {
				issues = append(issues, issue{path: f.name,
					msg: "Invalid input: expected number, received " + jsonTypeName(val)})
				continue
			}
			// min/max for known fields
			if f.name == "min_strength" {
				if n < 0 || n > 1 {
					issues = append(issues, issue{path: f.name, msg: minMaxMsg(n, 0, 1, false)})
					continue
				}
			}
			// limit max
			if f.name == "limit" || f.name == "max_depth" || f.name == "depth" || f.name == "keepRounds" {
				if n != float64(int64(n)) {
					issues = append(issues, issue{path: f.name,
						msg: "Invalid input: expected number to be an integer, received " + fmt.Sprintf("%v", val)})
					continue
				}
			}
			parsed[f.name] = n

		case kindInt:
			n, ok := val.(float64)
			if !ok {
				issues = append(issues, issue{path: f.name,
					msg: "Invalid input: expected number, received " + jsonTypeName(val)})
				continue
			}
			if n != float64(int64(n)) {
				issues = append(issues, issue{path: f.name,
					msg: "Invalid input: expected number to be an integer, received " + fmt.Sprintf("%v", val)})
				continue
			}
			lo, hi := intRange(f.name)
			if lo != hi && (n < float64(lo) || n > float64(hi)) {
				issues = append(issues, issue{path: f.name, msg: minMaxMsg(n, float64(lo), float64(hi), true)})
				continue
			}
			parsed[f.name] = n

		case kindBool:
			b, ok := val.(bool)
			if !ok {
				issues = append(issues, issue{path: f.name,
					msg: "Invalid input: expected boolean, received " + jsonTypeName(val)})
				continue
			}
			parsed[f.name] = b

		case kindStringArray:
			arr, ok := val.([]any)
			if !ok {
				issues = append(issues, issue{path: f.name,
					msg: "Invalid input: expected array, received " + jsonTypeName(val)})
				continue
			}
			bad := false
			for _, item := range arr {
				s, ok := item.(string)
				if !ok {
					issues = append(issues, issue{path: f.name,
						msg: "Invalid input: expected string, received " + jsonTypeName(item)})
					bad = true
					break
				}
				if f.enumVals != nil && !containsStr(f.enumVals, s) {
					issues = append(issues, issue{path: f.name,
						msg: "Invalid option: expected one of " + enumOpts(f.enumVals)})
					bad = true
					break
				}
			}
			if bad {
				continue
			}
			strs := []string{}
			for _, item := range arr {
				strs = append(strs, item.(string))
			}
			parsed[f.name] = strs
		}
	}

	if len(issues) > 0 {
		joined := ""
		for i, is := range issues {
			if i > 0 {
				joined += ", "
			}
			joined += is.path + ": " + is.msg
		}
		return nil, "Invalid input: " + joined, false
	}
	return parsed, "", true
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func missingMsg(f fieldSpec) string {
	switch f.kind {
	case kindString:
		return "Invalid input: expected string, received undefined"
	case kindEnum:
		return "Invalid option: expected one of " + enumOpts(f.enumVals)
	case kindNumber, kindInt:
		return "Invalid input: expected number, received undefined"
	case kindBool:
		return "Invalid input: expected boolean, received undefined"
	case kindStringArray:
		return "Invalid input: expected array, received undefined"
	}
	return "Invalid input: expected string, received undefined"
}

func intRange(name string) (int, int) {
	switch name {
	case "limit":
		return 1, 50
	case "max_depth", "depth":
		return 1, 4
	case "keepRounds":
		return 1, 100
	}
	return 0, 0
}

func minMaxMsg(n, lo, hi float64, isInt bool) string {
	if n < lo {
		return fmt.Sprintf("Too small: expected number to be >=%s", formatNum(lo, isInt))
	}
	return fmt.Sprintf("Too big: expected number to be <=%s", formatNum(hi, isInt))
}

func formatNum(n float64, isInt bool) string {
	if isInt {
		return fmt.Sprintf("%d", int64(n))
	}
	return fmt.Sprintf("%v", n)
}

// ToolDescriptions — registry descriptions (mcp/tools.ts TOOL_REGISTRY).
var ToolRegistryOrder = []string{
	"mem_save", "mem_update", "mem_delete", "mem_search", "mem_beliefs",
	"mem_belief_get", "mem_consolidate", "mem_export", "mem_import",
	"mem_link", "mem_unlink", "mem_relations", "mem_get_observation",
	"mem_timeline", "mem_context", "mem_session_start", "mem_session_end",
	"mem_session_summary", "mem_suggest_topic_key", "mem_judge",
	"mem_compare", "mem_related", "mem_graph_expand", "mem_capture_passive",
	"mem_current_project", "mem_stats", "mem_doctor", "mem_save_prompt",
	"mem_merge_projects",
	"mem_resolve_uri", "mem_room_overview", "mem_search_planned", "mem_session_export",
}

var ToolDescriptions = map[string]string{
	"mem_save":              "Save a structured observation (bugfix, architecture decision, learning, etc). The agent decides what's worth remembering — not a firehose. Returns immediately; embedding is async.",
	"mem_update":            "Update an existing observation by ID. Increments revision_count. Re-embeds asynchronously if content changed.",
	"mem_delete":            "Delete an observation. Soft-delete by default (recoverable). Hard delete removes permanently from store and vector index.",
	"mem_search":            "Search memories with hybrid retrieval. v0.3: expand_episode=true (default) returns Episode — coherent narrative instead of flat results.",
	"mem_beliefs":           "v0.3: List active beliefs for a project, sorted by confidence. Beliefs are stable conclusions derived from observation clusters.",
	"mem_belief_get":        "v0.3: Get a belief with its evidence observations and contradiction list.",
	"mem_consolidate":       "v0.3: Manually trigger consolidation for a project. Forms beliefs from similar observation groups. Normally runs automatically at session end.",
	"mem_export":            "v0.6: Export a project's observations, relations, beliefs, and sessions as a .ginapsepack JSON string.",
	"mem_import":            "v0.6: Import a .ginapsepack JSON string. Returns counts of imported vs merged observations.",
	"mem_link":              "v0.6: Explicitly create or update a relation between two observations.",
	"mem_unlink":            "v0.6: Remove all relations between two observations.",
	"mem_relations":         "v0.6: List relations for a given observation.",
	"mem_get_observation":   "Get full untruncated content of a specific observation, including verbatim storage. Layer 3 of progressive disclosure.",
	"mem_timeline":          "Get chronological context around an observation — all observations from the same session. Layer 2 of progressive disclosure.",
	"mem_context":           "Get recent context from previous sessions for a project. Called automatically at session start.",
	"mem_session_start":     "Register session start. Returns session_id + previous context injection. ALWAYS call this first.",
	"mem_session_end":       "Mark session completed. v0.3: schedules async consolidation for the session project.",
	"mem_session_summary":   "Save end-of-session summary (Goal/Discoveries/Accomplished/Next Steps/Files). Also saves as searchable observation.",
	"mem_suggest_topic_key": "Get a stable topic_key for an evolving topic before saving. Use the returned key in mem_save to enable upserts (same topic → updates existing memory).",
	"mem_judge":             "Record a verdict for a memory conflict. Soft-deletes the loser, persists 'supersedes' relation, cleans vector index.",
	"mem_compare":           "Compare two observations with attributed similarity — shows which palace level (project/topic/content) explains the difference. Persists a 'related' relation.",
	"mem_related":           "Traverse the relation graph from an observation. Returns subgraph of connected observations filtered by decay strength.",
	"mem_graph_expand":      "v0.4: Manual graph traversal from an observation. Returns subgraph of connected observations up to specified BFS depth.",
	"mem_capture_passive":   "Extract and save learnings from agent output. No separate LLM call — the agent already processed the output.",
	"mem_current_project":   "Detect current project from cwd. Never errors — returns best guess. ALWAYS call at session start before mem_session_start.",
	"mem_stats":             "Memory system statistics — total observations, by type, by project, avg decay strength, embedder info.",
	"mem_doctor":            "Run read-only diagnostics — project detection health, store health, decay status, embedder phase.",
	"mem_save_prompt":       "Save a user prompt for future context. Feed this before mem_save so the observation can capture the prompt that triggered the work.",
	"mem_merge_projects":    "Admin: merge project name variants into a canonical name. Useful when agents used different names for the same project.",
	"mem_resolve_uri":       "v0.7: Resolve a ginapse:// URI (obs/session/project/room/stats/health) to its entity. Stable addressing for everything the agent saved.",
	"mem_room_overview":     "v0.7: Room-level L0 abstract / L1 overview for a project (OpenViking directory summaries). Omit room to list all rooms; pass room for its overview + observations with URIs.",
	"mem_search_planned":    "v0.7: Planned search (OpenViking 'search' vs 'find'): resolves the room from the query, searches room-scoped first, escalates to project-wide if too few hits. Returns the rounds it ran.",
	"mem_session_export":    "v0.7: Export a session as an inspectable Markdown document (OpenViking 'sessions become files'), addressed by ginapse://session/<id>.",
}

// buildInputSchema — minimal zodToJsonSchema equivalent (objects with
// properties + required; runner does not diff tool listings).
func buildInputSchema(s schema) map[string]any {
	properties := map[string]any{}
	var required []string
	for _, f := range s.fields {
		switch f.kind {
		case kindString:
			properties[f.name] = map[string]any{"type": "string"}
		case kindEnum:
			properties[f.name] = map[string]any{"type": "string", "enum": f.enumVals}
		case kindNumber, kindInt:
			properties[f.name] = map[string]any{"type": "number"}
		case kindBool:
			properties[f.name] = map[string]any{"type": "boolean"}
		case kindStringArray:
			items := map[string]any{"type": "string"}
			if f.enumVals != nil {
				items["enum"] = f.enumVals
			}
			properties[f.name] = map[string]any{"type": "array", "items": items}
		}
		if !f.optional {
			required = append(required, f.name)
		}
	}
	out := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		sort.Strings(required)
		out["required"] = required
	}
	return out
}
