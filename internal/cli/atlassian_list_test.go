package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"keen/internal/client"
	"keen/internal/config"
	"keen/internal/store"
)

func listTestStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.OpenWithContext(t.Context(), defaultDBPath("keen"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestAtlassianListPages(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	db := listTestStore(t)
	for _, tc := range []struct{ resource, body string }{
		{"worklog", `{"startAt":0,"maxResults":50,"total":2,"worklogs":[{"id":"1"},{"id":"2"}]}`},
		{"dashboard", `{"startAt":0,"maxResults":2,"dashboards":[{"id":"1"},{"id":"2"}]}`},
		{"changelog", `{"startAt":0,"maxResults":2,"histories":[{"id":"1"},{"id":"2"}]}`},
		{"servicedeskapi", `{"start":0,"limit":50,"size":2,"isLastPage":true,"_links":{},"values":[{"id":"1"},{"id":"2"}]}`},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			items, _, _ := extractPageItems([]byte(tc.body), &paginationDefaults{cursorParam: "cursor"})
			if len(items) != 2 {
				t.Errorf("sync found %d items, want 2", len(items))
			}
			checkCacheWarnings(t, func() {
				writeThroughCache(t.Context(), tc.resource, []byte(tc.body))
			})
			for _, id := range []string{"1", "2"} {
				if _, err := db.Get(tc.resource, id); err != nil {
					t.Errorf("missing cached item %s: %v", id, err)
				}
			}
		})
	}
}

func TestAtlassianListSyncOffsets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("startAt") == "1" {
			_, _ = io.WriteString(w, `{"startAt":1,"maxResults":1,"total":2,"dashboards":[{"id":"2"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"startAt":0,"maxResults":1,"total":2,"dashboards":[{"id":"1"}]}`)
	}))
	defer srv.Close()
	t.Setenv("HOME", t.TempDir())
	c := client.New(&config.Config{BaseURL: srv.URL}, 0, 0)
	db := listTestStore(t)
	res := syncResource(t.Context(), c, db, "dashboard", "", true, 3, false, nil, io.Discard)
	if res.Err != nil || res.Count != 2 {
		t.Fatalf("sync count=%d error=%v", res.Count, res.Err)
	}
	if _, err := db.Get("dashboard", "2"); err != nil {
		t.Fatal(err)
	}
}

func TestAtlassianListCommentIDs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"startAt":0,"maxResults":100,"total":1,"values":[{"id":"42","body":"from POST"}]}`)
	}))
	defer srv.Close()
	if _, err := runTestCLICmd(t, srv.URL, "comment", "--ids", "[42]", "--agent"); err != nil {
		t.Fatal(err)
	}
	db := listTestStore(t)
	if item, err := db.Get("comment", "42"); err != nil || !strings.Contains(string(item), "from POST") {
		t.Fatalf("comment %s, err %v", item, err)
	}
}

func TestAtlassianListByParent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "DEMO-1") {
			_, _ = io.WriteString(w, `{"startAt":0,"maxResults":1,"comments":[{"id":"1","body":"first"}]}`)
			return
		}
		var rows []string
		for i := 1; i <= 201; i++ {
			rows = append(rows, fmt.Sprintf(`{"id":"%d","body":"second"}`, i))
		}
		_, _ = fmt.Fprintf(w, `{"startAt":0,"maxResults":201,"comments":[%s]}`, strings.Join(rows, ","))
	}))
	defer srv.Close()
	args := func(key, source string) []string {
		return []string{"issue", "comment", "get", key, "--data-source", source, "--json", "--no-cache"}
	}
	if _, err := runTestCLICmd(t, srv.URL, args("DEMO-1", "auto")...); err != nil {
		t.Fatal(err)
	}
	if _, err := runConfiguredCLI(t, args("DEMO-2", "live")...); err != nil {
		t.Fatal(err)
	}
	writeThroughCache(t.Context(), "comment", []byte(`[{"id":"old","body":"unknown parent"}]`))
	srv.Close()
	for _, tc := range []struct {
		key, source, body string
		count             int
	}{
		{"DEMO-1", "local", "first", 1}, {"DEMO-2", "local", "second", 201}, {"DEMO-1", "auto", "first", 1},
	} {
		out, err := runConfiguredCLI(t, args(tc.key, tc.source)...)
		if err != nil {
			t.Error(err)
			continue
		}
		var env struct {
			Results []struct{ Body string }
			Meta    struct{ Source string }
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatal(err)
		}
		if len(env.Results) != tc.count || env.Meta.Source != "local" {
			t.Errorf("%s (%s): %d rows from %s, want %d local", tc.key, tc.source, len(env.Results), env.Meta.Source, tc.count)
		}
		for _, row := range env.Results {
			if row.Body != tc.body {
				t.Errorf("%s received foreign body %q", tc.key, row.Body)
				break
			}
		}
	}
	if _, err := runConfiguredCLI(t, args("DEMO-3", "local")...); err == nil || !strings.Contains(err.Error(), "no local data") {
		t.Errorf("uncached issue error = %v", err)
	}
}

func TestAtlassianListCompact(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		page, want string
	}{
		{"footer", []string{"footer-comments", "get"}, `{"results":[{"id":"1","body":{"storage":{"value":"footer text"}},"version":{"number":1}}]}`, "footer text"},
		{"mixed", []string{"servicedeskapi", "get-request-comments", "DEMO-1"}, `{"start":0,"limit":2,"isLastPage":true,"values":[{"id":"1","body":"original text","created":{}},{"id":"2","created":{},"attachments":[{"id":"3"}]}]}`, "original text"},
		{"expanded", []string{"workflows", "search", "--expand", "values.transitions"}, `{"startAt":0,"maxResults":1,"total":1,"values":[{"id":"1","transitions":[{"name":"Start review"}],"unrequested":[1]}]}`, "Start review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, tc.page) }))
			defer srv.Close()
			out, err := runTestCLICmd(t, srv.URL, append(tc.args, "--all", "--agent", "--no-cache")...)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, tc.want) || strings.Contains(out, "unrequested") {
				t.Errorf("want %q in compact results, got %s", tc.want, out)
			}
		})
	}
}

func TestAtlassianListAllCommentPages(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		args                      []string
		param, value, first, last string
	}{
		{"desk", []string{"servicedeskapi", "get-request-comments", "DEMO-1"}, "start", "1", `{"start":0,"limit":1,"isLastPage":false,"values":[{"id":"1","body":"first page"}]}`, `{"start":1,"limit":1,"isLastPage":true,"values":[{"id":"2","body":"second page"}]}`},
		{"wiki", []string{"inline-comments", "get"}, "cursor", "two", `{"results":[{"id":"1","body":"first page"}],"_links":{"next":"/wiki/api/v2/inline-comments?cursor=two"}}`, `{"results":[{"id":"2","body":"second page"}],"_links":{}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get(tc.param) == tc.value {
					_, _ = io.WriteString(w, tc.last)
					return
				}
				_, _ = io.WriteString(w, tc.first)
			}))
			defer srv.Close()
			out, err := runTestCLICmd(t, srv.URL, append(tc.args, "--all", "--agent", "--no-cache")...)
			if err != nil || strings.Count(out, "first page") != 1 || strings.Count(out, "second page") != 1 {
				t.Fatalf("expected both comment pages once: %s (%v)", out, err)
			}
		})
	}
}

func TestAtlassianListSyncedParent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"results":[{"id":"1","body":"%s"}]}`, r.URL.Path)
	}))
	defer srv.Close()
	t.Setenv("HOME", t.TempDir())
	db := listTestStore(t)
	if _, _, err := db.UpsertBatch("pages", []json.RawMessage{[]byte(`{"id":"10"}`), []byte(`{"id":"11"}`)}); err != nil {
		t.Fatal(err)
	}
	c := client.New(&config.Config{BaseURL: srv.URL}, 0, 0)
	dep := dependentResourceDef{Name: "pages_footer_comments", ParentTable: "pages", ParentIDParam: "id", PathTemplate: "/pages/{id}/footer-comments"}
	res := syncDependentResource(t.Context(), c, db, dep, "", true, 2, false, nil, io.Discard)
	if res.Err != nil || res.Count != 2 {
		t.Fatalf("sync count=%d error=%v", res.Count, res.Err)
	}
	data, _, err := resolveLocal(t.Context(), &rootFlags{}, io.Discard, "footer-comments", true, "/wiki/api/v2/pages/10/footer-comments", nil, "user_requested")
	if err != nil || !strings.Contains(string(data), "/pages/10/") || strings.Contains(string(data), "/pages/11/") {
		t.Fatalf("wrong page comments %s (%v)", data, err)
	}
}

func TestAtlassianListServiceDeskMetadata(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	db := listTestStore(t)
	page := json.RawMessage(`{"_expands":["comment"],"start":0,"limit":10,"isLastPage":true,"values":[{"issueId":"42","issueKey":"HD-42"},{"issueId":"43","issueKey":"HD-43"}]}`)
	items, _, _ := extractPageItems(page, &paginationDefaults{})
	if len(items) != 2 {
		t.Errorf("sync found %d requests, want 2", len(items))
	}
	checkCacheWarnings(t, func() {
		writeThroughCache(t.Context(), "servicedeskapi", page)
	})
	for _, id := range []string{"42", "43"} {
		if _, err := db.Get("servicedeskapi", id); err != nil {
			t.Errorf("request %s missing: %v", id, err)
		}
	}
}
