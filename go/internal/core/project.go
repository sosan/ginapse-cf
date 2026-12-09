package core

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Fase 12/25 — project auto-detection (Engram-style): explicit project >
// GINAPSE_PROJECT > git remote of enclosing repo > cwd basename.

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// NormalizeProjectName — lowercase, non-alnum → '-', trimmed.
func NormalizeProjectName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = nonAlnum.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

// DetectProject — resolves the project for the current process.
// env GINAPSE_PROJECT wins; otherwise walk up from cwd looking for .git and
// parse the origin remote URL; fallback: basename of cwd.
func DetectProject(cwd string) string {
	if p := os.Getenv("GINAPSE_PROJECT"); p != "" {
		return NormalizeProjectName(p)
	}
	if root, remote := findGitRemote(cwd); remote != "" {
		_ = root
		return NormalizeProjectName(remote)
	}
	return NormalizeProjectName(filepath.Base(cwd))
}

// findGitRemote — walks up from dir to find .git; returns (root, repoName)
// where repoName is the basename of the origin URL (sans .git).
func findGitRemote(dir string) (string, string) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", ""
	}
	for d := abs; ; {
		gitDir := filepath.Join(d, ".git")
		if st, err := os.Stat(gitDir); err == nil {
			if st.IsDir() {
				if name := parseOrigin(filepath.Join(gitDir, "config")); name != "" {
					return d, name
				}
			} else {
				// .git file (worktree): "gitdir: <path>"
				if b, err := os.ReadFile(gitDir); err == nil {
					line := strings.TrimSpace(string(b))
					if strings.HasPrefix(line, "gitdir:") {
						gd := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
						if !filepath.IsAbs(gd) {
							gd = filepath.Join(d, gd)
						}
						if name := parseOrigin(filepath.Join(gd, "config")); name != "" {
							return d, name
						}
					}
				}
			}
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", ""
		}
		d = parent
	}
}

// parseOrigin — extracts repo name from [remote "origin"] url in .git/config.
func parseOrigin(configPath string) string {
	b, err := os.ReadFile(configPath)
	if err != nil {
		return ""
	}
	inOrigin := false
	for _, line := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			inOrigin = t == `[remote "origin"]`
			continue
		}
		if inOrigin && strings.HasPrefix(t, "url") {
			parts := strings.SplitN(t, "=", 2)
			if len(parts) != 2 {
				return ""
			}
			url := strings.TrimSpace(parts[1])
			url = strings.TrimSuffix(url, ".git")
			// git@host:owner/repo.git → repo ; https://host/owner/repo → repo
			if i := strings.LastIndexAny(url, "/:"); i >= 0 && i < len(url)-1 {
				return url[i+1:]
			}
			return url
		}
	}
	return ""
}
