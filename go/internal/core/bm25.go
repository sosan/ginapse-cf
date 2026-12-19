package core

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// BM25Okapi constants (rank_bm25 parity): k1 and b.
const (
	BM25K1 = 1.2
	BM25B  = 0.75
)

// Tokenize reproduces ClickHouse `splitByNonAlpha(lowerUTF8(s))`:
// lowercase Unicode-aware, split on any non-alphanumeric rune (word characters only).
// CH treats '_' as a separator and splits on multibyte boundaries the same way.
// Note: CH's lowerUTF8 is ASCII-centric for case folding; Go uses full Unicode lowercase.
// For the LoCoMo corpus (mostly ASCII/Latin) they agree.
func Tokenize(s string) []string {
	lower := strings.ToLower(s)
	out := make([]string, 0, len(lower)/8+1)
	start := -1
	for i, r := range lower {
		if isWordRune(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, lower[start:i])
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, lower[start:])
	}
	return out
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// BM25Score computes the Okapi BM25 score for a single doc against query term TFs.
// Uses the "plus-one" IDF (log(1 + (N - df + 0.5)/(df + 0.5))), always non-negative.
// rank_bm25's BM25Okapi uses raw log which can go negative; the difference is
// monotonic and documented.
func BM25Score(tf, docLen, df, N int, avgDL float64) float64 {
	if N == 0 || tf <= 0 {
		return 0
	}
	idf := math.Log1p((float64(N) - float64(df) + 0.5) / (float64(df) + 0.5))
	f := float64(tf)
	tfNorm := f * (BM25K1 + 1) / (f + BM25K1*(1-BM25B+BM25B*(float64(docLen)/avgDL)))
	return idf * tfNorm
}

// SortBM25Results sorts (docID, score) desc by score, ties broken by docID asc.
func SortBM25Results(scores []SearchResult) {
	sort.SliceStable(scores, func(i, j int) bool {
		if scores[i].Score == scores[j].Score {
			return scores[i].Obs.ID < scores[j].Obs.ID
		}
		return scores[i].Score > scores[j].Score
	})
}
