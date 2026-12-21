package cli

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"keen/internal/client"
	"keen/internal/store"
)

// Observe each page before --all flattens it. A successful command can still
// have stopped at the page limit or received only part of the list.
type listRead struct {
	*client.Client
	count             int
	invalid, complete bool
}

func newListRead(c *client.Client, scope string, params map[string]string) *listRead {
	r := &listRead{Client: c, invalid: scope == ""}
	for key, value := range params {
		if value == "" {
			continue
		}
		switch key {
		case "orderBy", "expand", "maxResults", "limit":
		case "startAt", "start":
			if value != "0" {
				r.invalid = true
			}
		default:
			r.invalid = true
		}
	}
	return r
}

func (r *listRead) GetWithHeaders(ctx context.Context, path string, params, headers map[string]string) (json.RawMessage, error) {
	data, err := r.Client.GetWithHeaders(ctx, path, params, headers)
	if err == nil {
		r.observe(data)
	}
	return data, err
}

func (r *listRead) observe(data json.RawMessage) {
	if r.invalid {
		return
	}
	var obj map[string]json.RawMessage
	if r.complete || json.Unmarshal(data, &obj) != nil {
		r.invalid = true
		r.complete = false
		return
	}
	items, key, ok := atlassianPage(obj)
	if !ok || string(obj[key]) != strconv.Itoa(r.count) {
		r.invalid = true
		return
	}
	r.count += len(items)
	if key == "start" {
		r.complete = string(obj["isLastPage"]) == "true"
		return
	}
	last := string(obj["isLast"])
	if obj["total"] != nil {
		r.complete = string(obj["total"]) == strconv.Itoa(r.count) && (last == "" || last == "true")
	} else {
		r.complete = last == "true"
	}
}

func commentListPath(path string) string {
	return path[:strings.LastIndexByte(path, '/')]
}

func cacheIssueComment(ctx context.Context, path string, data json.RawMessage) {
	items := mutationResponseEntityItems("comment", data, "")
	if len(items) == 0 {
		return
	}
	db, err := store.OpenWithContext(ctx, defaultDBPath("keen"))
	if err != nil {
		return
	}
	defer db.Close()
	_, _, _ = db.UpsertListBatch("comment", path, items)
}

func removeIssueComment(ctx context.Context, path, id string) {
	db, err := store.OpenWithContext(ctx, defaultDBPath("keen"))
	if err != nil {
		return
	}
	defer db.Close()
	_ = db.DeleteComment(commentListPath(path), id)
}
