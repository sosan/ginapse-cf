package core

import (
	"slices"
	"testing"
)

// Fixtures captured from ClickHouse 25.8:
//
//	SELECT splitByNonAlpha(lowerUTF8('<input>'))
//
// Keep these in sync if CH tokenization behavior changes.
func TestTokenizeParityWithClickHouse(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"Hello, WORLD! foo_bar 123  múltiple_espacios  C++ C# niño test-case café", []string{"hello", "world", "foo", "bar", "123", "múltiple", "espacios", "c", "c", "niño", "test", "case", "café"}},
		{"abc123def A_b-c.d!e/f (g)", []string{"abc123def", "a", "b", "c", "d", "e", "f", "g"}},
		{"!!!", []string{}},
		{"A B\tc\nd  e", []string{"a", "b", "c", "d", "e"}},
		{"ümlaut Grösse œuvre über", []string{"ümlaut", "grösse", "œuvre", "über"}},
	}
	for _, tc := range cases {
		got := Tokenize(tc.in)
		if !slices.Equal(got, tc.want) {
			t.Errorf("Tokenize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBM25ScoreOrdering(t *testing.T) {
	// N=100 docs, avgdl=10, term df=5, docLen=10, tf=2
	score := BM25Score(2, 10, 5, 100, 10)
	if score <= 0 {
		t.Fatalf("expected positive score, got %f", score)
	}
	// Higher tf must score higher
	if BM25Score(3, 10, 5, 100, 10) <= score {
		t.Fatal("higher tf should score higher")
	}
	// Higher df must score lower (IDF decreases)
	if BM25Score(2, 10, 50, 100, 10) >= score {
		t.Fatal("higher df should score lower")
	}
	// Longer doc (above avgdl) scores lower for same tf
	if BM25Score(2, 20, 5, 100, 10) >= score {
		t.Fatal("longer doc should score lower with b=0.75")
	}
	// tf=0 yields 0
	if BM25Score(0, 10, 5, 100, 10) != 0 {
		t.Fatal("tf=0 must score 0")
	}
}
