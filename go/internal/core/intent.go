// Package core — port of src/core/intent.ts.
package core

import (
	"regexp"
	"sort"
	"strings"
)

type RetrievalIntentType = string

const (
	IntentFactual     = "factual"
	IntentProcedural  = "procedural"
	IntentComparative = "comparative"
	IntentExploratory = "exploratory"
	IntentTemporal    = "temporal"
)

type RetrievalIntent struct {
	Type     RetrievalIntentType `json:"type"`
	Query    string              `json:"query"`
	Priority float64             `json:"priority"`
}

var (
	reComparative     = regexp.MustCompile(`\b(compare|versus| vs |difference between)\b`)
	reProcedural      = regexp.MustCompile(`(?i)^(how to|how do i|implement|steps|procedure)\b`)
	reProceduralStrip = regexp.MustCompile(`(?i)^(how to|how do i|implement)\s+`)
	reTemporal        = regexp.MustCompile(`\b(recent|recently|timeline|when|changed|evolved|history)\b`)
	reExploratory     = regexp.MustCompile(`\b(main topics|what topics|overview|explore|missing|unknown|coverage)\b`)
	reGotcha          = regexp.MustCompile(`\b(gotcha|gotchas|pitfall|edge case)\b`)
	reCompareLead     = regexp.MustCompile(`(?i)^compare\s+`)
	reVersus          = regexp.MustCompile(`(?i)\s+versus\s+`)
	reAnd             = regexp.MustCompile(`(?i)\s+and\s+`)
	reSplitVs         = regexp.MustCompile(`(?i)\s+vs\s+`)
	reLeadIn          = regexp.MustCompile(`(?i)^(how to|how do i)\s+`)
)

type IntentAnalyzer struct{}

// Analyze — intent.ts, JS `?i` flags preserved case-insensitively where used
// (lower is lowercased; temporal/comparative/exploratory regexes run on the
// lowercased text in TS).
func (IntentAnalyzer) Analyze(query string) []RetrievalIntent {
	trimmed := TrimJS(query)
	lower := strings.ToLower(trimmed)
	intents := []RetrievalIntent{}

	if matchLower(reComparative, lower) {
		intents = append(intents, comparative(trimmed)...)
	}
	if reProcedural.MatchString(lower) {
		stripped := stripLeadIn(trimmed)
		if stripped == "" {
			stripped = trimmed
		}
		intents = append(intents, RetrievalIntent{Type: "procedural", Query: stripped, Priority: 0.9})
	}
	if matchLower(reTemporal, lower) {
		intents = append(intents, RetrievalIntent{Type: "temporal", Query: trimmed, Priority: 0.75})
	}
	if matchLower(reExploratory, lower) {
		intents = append(intents, RetrievalIntent{Type: "exploratory", Query: trimmed, Priority: 0.7})
	}
	if matchLower(reGotcha, lower) {
		intents = append(intents, RetrievalIntent{Type: "factual", Query: focusGotchas(trimmed), Priority: 0.65})
	}
	if len(intents) == 0 || !anyFactual(intents) {
		intents = append(intents, RetrievalIntent{Type: "factual", Query: trimmed, Priority: 0.5})
	}
	res := dedupIntents(intents)
	if len(res) > 5 {
		res = res[:5]
	}
	return res
}

// matchLower — TS uses case-sensitive \b regex on the lowercased query.
func matchLower(re *regexp.Regexp, lower string) bool { return re.MatchString(lower) }

func anyFactual(in []RetrievalIntent) bool {
	for _, i := range in {
		if i.Type == "factual" {
			return true
		}
	}
	return false
}

func comparative(query string) []RetrievalIntent {
	normalized := reCompareLead.ReplaceAllString(query, "")
	normalized = reVersus.ReplaceAllString(normalized, " vs ")
	normalized = reAnd.ReplaceAllString(normalized, " vs ")
	parts := reSplitVs.Split(normalized, -1)
	var trimmedParts []string
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t != "" {
			trimmedParts = append(trimmedParts, t)
		}
	}
	result := []RetrievalIntent{{Type: "comparative", Query: normalized, Priority: 1.0}}
	for i := 0; i < len(trimmedParts) && i < 2; i++ {
		result = append(result, RetrievalIntent{Type: "factual", Query: trimmedParts[i] + " auth", Priority: 0.6})
	}
	return result
}

func stripLeadIn(query string) string {
	return strings.TrimSpace(reProceduralStrip.ReplaceAllString(query, ""))
}

func focusGotchas(query string) string {
	cleaned := strings.TrimSpace(reLeadIn.ReplaceAllString(query, ""))
	if strings.Contains(cleaned, "gotcha") {
		return cleaned
	}
	return cleaned + " gotchas"
}

func dedupIntents(intents []RetrievalIntent) []RetrievalIntent {
	// TS: intents.sort((a, b) => b.priority - a.priority) — stable sort
	sort.SliceStable(intents, func(i, j int) bool { return intents[i].Priority > intents[j].Priority })
	seen := map[string]bool{}
	result := []RetrievalIntent{}
	for _, intent := range intents {
		key := intent.Type + ":" + strings.ToLower(intent.Query)
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, intent)
	}
	return result
}

// TrimJS — JS String.prototype.trim approximation (Go TrimSpace strips the
// same unicode whitespace set, including NBSP/U+0085/BOM).
func TrimJS(s string) string { return strings.TrimSpace(s) }
