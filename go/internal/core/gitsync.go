package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Fase 12/25 — git sync: export/import project memory as commiteable files
// under <dir>/.ginapse/ (Engram-style .engram/, but for ginapse).

const GinapseDir = ".ginapse"

// ExportProject — writes all shareable observations of a project to
// <dir>/.ginapse/memories-<project>.jsonl. Privacy session/redacted never
// leaves the machine (same guardrail as the rest of the system).
func (c *GinapseCore) ExportProject(project, dir string) (map[string]any, error) {
	obs, err := c.store.GetAll(project, 1_000_000)
	if err != nil {
		return nil, err
	}
	outDir := filepath.Join(dir, GinapseDir)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(outDir, "memories-"+NormalizeProjectName(project)+".jsonl")
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	exported := 0
	for _, o := range obs {
		if o.Privacy == "session" || o.Privacy == "redacted" || o.DeletedAt != nil {
			continue
		}
		b, err := json.Marshal(o)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(b); err != nil {
			return nil, err
		}
		if err := w.WriteByte('\n'); err != nil {
			return nil, err
		}
		exported++
	}
	if err := w.Flush(); err != nil {
		return nil, err
	}
	return map[string]any{"path": path, "exported": exported, "project": project}, nil
}

// ImportProject — reads <dir>/.ginapse/memories-*.jsonl and saves each
// observation into `project`, skipping duplicates by content_hash.
func (c *GinapseCore) ImportProject(dir, project string) (map[string]any, error) {
	matches, err := filepath.Glob(filepath.Join(dir, GinapseDir, "memories-*.jsonl"))
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("no hay archivos %s en %s", GinapseDir+"/memories-*.jsonl", dir)
	}
	imported, skipped := 0, 0
	for _, path := range matches {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var o Observation
			if err := json.Unmarshal([]byte(line), &o); err != nil {
				f.Close()
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			if o.Privacy == "session" || o.Privacy == "redacted" {
				skipped++
				continue
			}
			o.Project = project
			// dedup con el mismo hash que calcula MemSave
			h := HashObservation(o.Title, o.Type, o.Content, o.Scope)
			if _, ok, _ := c.store.FindByHash(h, project, 0); ok {
				skipped++
				continue
			}
			if _, err := c.MemSave(MemSaveInput{
				Title: o.Title, Type: o.Type, Content: o.Content, Verbatim: o.Verbatim,
				TopicKey: o.TopicKey, Scope: o.Scope, Project: project, SessionID: o.SessionID,
				Agent: o.Agent, Privacy: o.Privacy,
			}); err != nil {
				f.Close()
				return nil, err
			}
			imported++
		}
		if err := sc.Err(); err != nil {
			f.Close()
			return nil, err
		}
		f.Close()
	}
	return map[string]any{"imported": imported, "skipped": skipped, "project": project}, nil
}
