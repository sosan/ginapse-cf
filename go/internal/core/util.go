package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
)

// jsonMarshal is a tiny helper so types.go can build optional JSON payloads.
func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// GenerateID — crypto.randomUUID() (v4).
func GenerateID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}

var privateTagStart = regexp.MustCompile(`(?i)<(private|secret|token)>`)

// StripPrivate — privacy.ts stripPrivate: replaces <tag>…</tag> (same tag,
// multiline) with [REDACTED], then trims. JS semantics: each non-overlapping
// match scans left→right.
func StripPrivate(text string) string {
	var out strings.Builder
	pos := 0
	for {
		loc := privateTagStart.FindStringSubmatchIndex(text[pos:])
		if loc == nil {
			break
		}
		// loc[0..1] = opening tag span; tag name in loc[2..3]
		openEnd := loc[1]
		tag := text[pos+loc[2] : pos+loc[3]]
		closing := "</" + tag + ">"
		idx := strings.Index(strings.ToLower(text[pos+openEnd:]), strings.ToLower(closing))
		if idx < 0 {
			out.WriteString(text[pos : pos+openEnd])
			pos += openEnd
			continue
		}
		out.WriteString(text[pos : pos+loc[0]])
		out.WriteString("[REDACTED]")
		pos += openEnd + idx + len(closing)
	}
	out.WriteString(text[pos:])
	return strings.TrimSpace(out.String())
}

// HashObservation — sha256(`${title}|${type}|${content}|${scope ?? "project"}`) hex, first 16 chars.
func HashObservation(title, typ, content, scope string) string {
	if scope == "" {
		scope = "project"
	}
	text := title + "|" + typ + "|" + content + "|" + scope
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])[:16]
}

// CosineSim — identical loop/sum order to TS (float64 accumulated in order).
func CosineSim(a, b []float64) float64 {
	// Dim mismatch (e.g. Ollama 768d mixed with the offline fallback 256d):
	// TS reads b[i] past the end → undefined → NaN score. Go must not panic;
	// 0.0 = "no similarity" and ranks the match last.
	if len(a) != len(b) {
		return 0
	}
	dot, normA, normB := 0.0, 0.0, 0.0
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	return dot / (math.Sqrt(normA)*math.Sqrt(normB) + 1e-8)
}

// ─────────────────────────────────────────────
// ginapse:// URI scheme — stable addressing (utils.ts parity).
// Segments are raw (must not contain "/").
// ─────────────────────────────────────────────

func ObsURI(id string) string { return "ginapse://obs/" + id }

func SessionURI(id string) string { return "ginapse://session/" + id }

func ProjectURI(project string) string { return "ginapse://project/" + project }

func RoomURI(project, room string) string {
	return "ginapse://project/" + project + "/room/" + room
}

// BuildRoom — topic_key "a/b" → "a".
func BuildRoom(topicKey string) string {
	if topicKey == "" {
		return ""
	}
	parts := strings.SplitN(topicKey, "/", 2)
	if len(parts) == 0 {
		return ""
	}
	return parts[0]
}

var excerptTail = regexp.MustCompile(`\s+\S*$`)

// BuildExcerpt — utils.ts (JS uses UTF-16 units; UTF-8 ASCII parity holds).
func BuildExcerpt(text string, maxLen int) string {
	if len([]rune(text)) <= maxLen {
		return text
	}
	r := []rune(text)[:maxLen]
	trimmed := excerptTail.ReplaceAllString(string(r), "")
	return trimmed + "…"
}

// TSCompatError reproduces JS `String(err)` shapes for wire parity.
type TSCompatError struct{ Msg string }

func (e *TSCompatError) Error() string { return e.Msg }

// utf16Slice0 — JS String.prototype.slice(0, n): truncates at n UTF-16 code
// units (surrogate pairs count as 2; short ASCII strings pass through).
func utf16Slice0(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

// DetectProjectName — ginapse.ts simplified 1-case variant (cwd basename).
func DetectProjectName(cwd string) string {
	name := ""
	for _, p := range strings.Split(cwd, "/") {
		if p != "" {
			name = p
		}
	}
	if name == "" {
		return "unknown"
	}
	return name
}
