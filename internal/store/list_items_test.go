package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func TestDeleteCommentAfterEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	const list = "/rest/api/3/issue/DEMO-1/comment"
	for _, edit := range []struct{ id, body string }{{"1", "old"}, {"1", "edit"}, {"2", "added"}, {"1", "detail"}, {"1", "lookup"}} {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		items := []json.RawMessage{[]byte(fmt.Sprintf(`{"id":"%s","body":"%s"}`, edit.id, edit.body))}
		if _, _, err := s.UpsertListBatch("comment", list, items); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("INSERT INTO resources_fts(resources_fts) VALUES('integrity-check')"); err != nil {
			t.Errorf("%s: %v", edit.body, err)
		}
		var integrity string
		if err := s.db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
			t.Errorf("%s: %v, %s", edit.body, err, integrity)
		}
		s.Close()
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.DeleteComment(list, "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("comment", "1"); err == nil {
		t.Error("deleted detail found")
	}
	if rows, err := s.Search("lookup", 10); err != nil || len(rows) != 0 {
		t.Fatalf("deleted comment in search: %s, %v", rows, err)
	}
	if rows, err := s.Search("added", 10); err != nil || len(rows) != 1 {
		t.Fatalf("missing other comment: %s, %v", rows, err)
	}
	rows, err := s.ListByPath(list)
	if err != nil || len(rows) != 1 {
		t.Fatalf("comments %s, error %v", rows, err)
	}
}

// Older databases created a quoted index before adding its column. SQLite
// indexed a string literal on first open, then treated it as a column on reopen.
func TestRepairLegacyListIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.Exec(`CREATE TABLE resources(id TEXT, resource_type TEXT,data JSON, synced_at DATETIME,updated_at DATETIME, PRIMARY KEY(resource_type,id));
 CREATE INDEX idx_resources_atlassian_access_policies_id ON resources("atlassian_access_policies_id");
 INSERT INTO resources(id,resource_type,data) VALUES('1','comment','{"id":"1","body":"before"}');
 PRAGMA user_version=2;`); err != nil {
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if row, err := db.Get("comment", "1"); err != nil || string(row) != `{"id":"1","body":"before"}` {
		t.Fatalf("lost comment: %s, %v", row, err)
	}
	var result string
	if err = db.db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Fatalf("legacy integrity %q: %v", result, err)
	}
	if err = db.DeleteComment("/rest/api/3/issue/DEMO-1/comment", "1"); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshCommentIDsKeepsParentsSeparate(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	paths := []string{"/rest/api/3/issue/DEMO-1/comment", "/rest/api/3/issue/DEMO-2/comment", "/pages/1/footer-comments"}
	for _, path := range paths {
		if _, _, err := db.UpsertListBatch("comment", path, []json.RawMessage{[]byte(`{"id":"1","body":"original"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := db.RefreshCommentIDs([]json.RawMessage{[]byte(`{"id":"1","body":"ambiguous"}`), []byte(`{"id":"2","body":"unknown"}`)}); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		rows, err := db.ListByPath(path)
		if err != nil || len(rows) != 1 || string(rows[0]) != `{"id":"1","body":"original"}` {
			t.Fatalf("%s got %s, %v", path, rows, err)
		}
	}
}
