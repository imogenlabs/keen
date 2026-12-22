package store

import "encoding/json"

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
	rows, err := s.db.Query("SELECT data FROM list_items WHERE list_path = ? ORDER BY rowid", path)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []json.RawMessage
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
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
