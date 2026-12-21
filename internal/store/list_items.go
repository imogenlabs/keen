package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// A resource ID can recur under different parents. A join to the generic
// resources table would return whichever parent's payload was written last.
const listItemsSchema = `CREATE TABLE IF NOT EXISTS list_items (
	list_path TEXT NOT NULL,
	id TEXT NOT NULL,
	data JSON NOT NULL,
	PRIMARY KEY (list_path, id)
)`

const upsertListItem = `INSERT INTO list_items (list_path, id, data) VALUES (?, ?, ?)
	ON CONFLICT(list_path, id) DO UPDATE SET data = excluded.data`

// ListByPath reads only items observed on this path. Legacy rows have no
// reliable parent and must never be used to fill an empty result.
func (s *Store) ListByPath(path string) ([]json.RawMessage, error) {
	rows, err := s.db.Query("SELECT id, data FROM list_items WHERE list_path = ? ORDER BY rowid", path)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []json.RawMessage
	for rows.Next() {
		var id, data string
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		if id == "" {
			if items == nil {
				items = []json.RawMessage{}
			}
			continue
		}
		items = append(items, json.RawMessage(data))
	}
	return items, rows.Err()
}

// Service Desk groups requests, users and attachments under one resource.
// Each uses a different identifier when there is no ordinary id.
func serviceDeskItemID(obj map[string]any) string {
	for _, key := range []string{"issueId", "accountId", "workspaceId"} {
		if id, ok := obj[key].(string); ok && id != "" {
			return id
		}
	}
	links, _ := obj["_links"].(map[string]any)
	self, _ := links["self"].(string)
	return self
}

type listWriteMode int

const (
	mergeList listWriteMode = iota
	replaceList
	refreshCommentIDs
)

// RefreshList only replaces a scoped list if every item can be accounted for.
// Partial pages and ambiguous IDs can add information but cannot prove removal.
func (s *Store) RefreshList(resourceType, path string, items []json.RawMessage) (int, int, error) {
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		var obj map[string]any
		if json.Unmarshal(item, &obj) != nil {
			break
		}
		id := ExtractResourceID(resourceType, obj)
		if id == "" || seen[id] {
			break
		}
		seen[id] = true
	}
	if path != "" && items != nil && len(seen) == len(items) {
		return s.saveList(resourceType, path, items, replaceList)
	}
	return s.UpsertListBatch(resourceType, path, items)
}

// ExtractResourceID never accepts an empty ID. Reserve it to distinguish
// a confirmed empty list from a path that has never been read.
func beginSnapshot(tx *sql.Tx, path string) error {
	if _, err := tx.Exec("DELETE FROM list_items WHERE list_path = ?", path); err != nil {
		return err
	}
	_, err := tx.Exec(upsertListItem, path, "", "null")
	return err
}

// RefreshCommentIDs updates only known Jira memberships. A lookup by ID
// alone cannot assign a comment to a parent or disambiguate a repeated ID.
func (s *Store) RefreshCommentIDs(items []json.RawMessage) (int, int, error) {
	return s.saveList("comment", "", items, refreshCommentIDs)
}

const updateKnownComment = `UPDATE list_items SET data = ? WHERE rowid = (
 SELECT min(rowid) FROM list_items
 WHERE id = ? AND list_path GLOB '/rest/api/3/issue/*/comment'
 HAVING count(*) = 1
)`

// DeleteComment removes the confirmed deletion from its parent and detail cache.
func (s *Store) DeleteComment(path, id string) (err error) {
	if id == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()
	if _, err := tx.Exec("DELETE FROM list_items WHERE list_path=? AND id=?", path, id); err != nil {
		return fmt.Errorf("list: %w", err)
	}
	if _, err := tx.Exec("DELETE FROM resources WHERE resource_type='comment' AND id=?", id); err != nil {
		return fmt.Errorf("resources: %w", err)
	}
	if _, err := tx.Exec("DELETE FROM comment WHERE id=?", id); err != nil {
		return fmt.Errorf("comment: %w", err)
	}
	if _, err := tx.Exec("DELETE FROM resources_fts WHERE rowid=?", ftsRowID("comment", id)); err != nil {
		return fmt.Errorf("index: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
