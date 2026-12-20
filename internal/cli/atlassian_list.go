package cli

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Only a fixed route can use the generic resource list. The resolved path
// includes every parent, even for nested routes with multiple parameters.
func (f *rootFlags) listPath(path string) string {
	if f != nil && f.pathTemplate == path {
		return ""
	}
	// Dependent sync uses Confluence paths relative to its v2 API root.
	return strings.TrimPrefix(path, "/wiki/api/v2")
}

// atlassianPage accepts a single array of records, including an empty page.
// Never guess between arrays or mistake a detail object for a list.
func atlassianPage(obj map[string]json.RawMessage) ([]json.RawMessage, string, bool) {
	if obj["id"] != nil {
		return nil, "", false
	}
	offset, limit := "startAt", "maxResults"
	if obj[offset] == nil {
		offset, limit = "start", "limit"
		if last := string(obj["isLastPage"]); last != "true" && last != "false" {
			return nil, "", false
		}
	}
	for _, field := range []string{offset, limit} {
		if _, err := strconv.ParseUint(string(obj[field]), 10, 63); err != nil {
			return nil, "", false
		}
	}
	var items []json.RawMessage
	for key, raw := range obj {
		if key == "_expands" || pageMetadataArrayKeys[key] || len(raw) == 0 || raw[0] != '[' {
			continue
		}
		if items != nil || json.Unmarshal(raw, &items) != nil {
			return nil, "", false
		}
		for _, item := range items {
			if len(item) == 0 || item[0] != '{' {
				return nil, "", false
			}
		}
	}
	return items, offset, items != nil
}

// Use the response offset and actual item count when the server caps the page.
func nextListOffset(obj map[string]json.RawMessage, offset string, count int) (string, bool) {
	if offset == "startAt" {
		return atlassianNextStartAt(obj, map[string]string{"startAt": string(obj[offset])}, count)
	}
	start, err := strconv.Atoi(string(obj["start"]))
	if err != nil || start < 0 || count == 0 || string(obj["isLastPage"]) != "false" {
		return "", false
	}
	return strconv.Itoa(start + count), true
}
