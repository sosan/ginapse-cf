package store

import "testing"

// Regression: namedToQ scanned the identifier starting at rest[0] (the '@'
// itself), so end stayed 0 and the index never advanced — infinite loop.
// Reproduces the parity hang on the duplicate-save path.
func TestNamedToQ(t *testing.T) {
	patch := map[string]any{"duplicate_count": 1, "last_seen_at": int64(2), "updated_at": int64(3)}
	q, args := namedToQ(
		"UPDATE observations SET duplicate_count = @duplicate_count, last_seen_at = @last_seen_at, updated_at = @updated_at WHERE id = @id",
		patch, "obs-1")
	want := "UPDATE observations SET duplicate_count = ?, last_seen_at = ?, updated_at = ? WHERE id = ?"
	if q != want {
		t.Fatalf("q = %q, want %q", q, want)
	}
	if len(args) != 4 || args[3] != "obs-1" {
		t.Fatalf("args = %v, want [1 2 3 obs-1]", args)
	}
}
