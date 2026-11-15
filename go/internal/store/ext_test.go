// Tests for the Fase 4 prod schema extension (ext.go): session_ext +
// EnsureProdSchema (pinned/saliency columns + repaired view).
package store

import (
	"database/sql"
	"errors"
	"testing"

	"ginapse-go/internal/core"
)

func newProdStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(t.TempDir()+"/test.db", SchemaSQL)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatalf("EnsureProdSchema: %v", err)
	}
	if err := st.EnsureSessionExt(); err != nil {
		t.Fatalf("EnsureSessionExt: %v", err)
	}
	return st
}

// The pre-existing latent break: on the bare local schema the view fails
// ("no such column: saliency") — parity with TS local.
func TestArchivableViewBrokenOnLocalSchema(t *testing.T) {
	st, err := Open(t.TempDir()+"/test.db", SchemaSQL)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	var one int64
	if err := st.db.QueryRow("SELECT 1 FROM archivable_observations LIMIT 1").Scan(&one); err == nil {
		t.Fatal("expected view failure on bare local schema (parity with TS local)")
	}
}

func TestEnsureProdSchemaRepairsView(t *testing.T) {
	st := newProdStore(t)
	var one int64
	if err := st.db.QueryRow("SELECT 1 FROM archivable_observations LIMIT 1").Scan(&one); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("view should be queryable after repair (got %v)", err)
	}
	// SELECT * keeps working with the appended columns (by-name scanner).
	if _, _, err := st.GetByID("nope"); err != nil {
		t.Fatalf("GetByID with extra columns: %v", err)
	}
}

func TestTouchSessionExt(t *testing.T) {
	st := newProdStore(t)
	// Unknown session → false, nothing written.
	touched, err := st.TouchSession("ghost", 123)
	if err != nil || touched {
		t.Fatalf("unknown session: touched=%v err=%v", touched, err)
	}
	// Create a session, then touch.
	sess := core.Session{ID: "sess-1", Project: "p", StartedAt: 1}
	if err := st.SaveSession(sess); err != nil {
		t.Fatalf("saveSession: %v", err)
	}
	touched, err = st.TouchSession("sess-1", 456)
	if err != nil || !touched {
		t.Fatalf("touch: touched=%v err=%v", touched, err)
	}
	var la int64
	if err := st.db.QueryRow("SELECT last_activity FROM session_ext WHERE session_id = 'sess-1'").Scan(&la); err != nil || la != 456 {
		t.Fatalf("last_activity=%v err=%v", la, err)
	}
	// Second touch upserts.
	if _, err := st.TouchSession("sess-1", 789); err != nil {
		t.Fatalf("second touch: %v", err)
	}
	if err := st.db.QueryRow("SELECT last_activity FROM session_ext WHERE session_id = 'sess-1'").Scan(&la); err != nil || la != 789 {
		t.Fatalf("upsert last_activity=%v err=%v", la, err)
	}
}

func TestMarkSessionCompressed(t *testing.T) {
	st := newProdStore(t)
	sess := core.Session{ID: "sess-2", Project: "p", StartedAt: 1}
	if err := st.SaveSession(sess); err != nil {
		t.Fatalf("saveSession: %v", err)
	}
	if err := st.MarkSessionCompressed("sess-2", "blob", 42); err != nil {
		t.Fatalf("mark: %v", err)
	}
	var blob string
	var at int64
	if err := st.db.QueryRow("SELECT compressed_blob, archived_at FROM session_ext WHERE session_id = 'sess-2'").Scan(&blob, &at); err != nil {
		t.Fatalf("read: %v", err)
	}
	if blob != "blob" || at != 42 {
		t.Fatalf("got blob=%q at=%d", blob, at)
	}
}
