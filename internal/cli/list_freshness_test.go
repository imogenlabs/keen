package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"keen/internal/client"
	"keen/internal/config"
)

const commentPath = "/rest/api/3/issue/DEMO-1/comment"

func localComments(t *testing.T, key string, want ...string) {
	t.Helper()
	out, err := runConfiguredCLI(t, "issue", "comment", "get", key, "--data-source", "local", "--json")
	var response struct{ Results []struct{ Body string } }
	if err != nil || json.Unmarshal([]byte(out), &response) != nil || response.Results == nil {
		t.Fatalf("expected a cached array for %s, got %s, %v", key, out, err)
	}
	var bodies []string
	for _, row := range response.Results {
		bodies = append(bodies, row.Body)
	}
	if !slices.Equal(bodies, want) {
		t.Errorf("got %q for %s, want %q", bodies, key, want)
	}
}

func TestListFreshnessRead(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pages []string
		want  []string
	}{
		{"empty", []string{`{"startAt":0,"maxResults":1,"total":0,"comments":[]}`}, nil},
		{"one", []string{`{"startAt":0,"maxResults":1,"total":1,"comments":[{"id":"1","body":"new"}]}`}, []string{"new"}},
		{"all", []string{`{"startAt":0,"maxResults":1,"total":2,"comments":[{"id":"1","body":"new"}]}`, `{"startAt":1,"maxResults":1,"total":2,"comments":[{"id":"2","body":"two"}]}`}, []string{"new", "two"}},
		{"partial", []string{`{"startAt":0,"maxResults":1,"total":2,"comments":[{"id":"1","body":"new"}]}`}, []string{"new", "keep"}},
		{"malformed", []string{`{"startAt":0,"maxResults":1,"total":1,"comments":[{"body":"no id"}]}`}, []string{"old", "keep"}},
		{"offset", []string{`{"startAt":2,"maxResults":1,"total":2,"comments":[]}`}, []string{"old", "keep"}},
		{"failed", []string{`{"startAt":0,"maxResults":1,"total":2,"comments":[{"id":"1","body":"new"}]}`, "error"}, []string{"old", "keep"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				page := tc.pages[0]
				if r.URL.Query().Get("startAt") == "1" {
					page = tc.pages[1]
				}
				if page == "error" {
					http.Error(w, "error", 400)
					return
				}
				_, _ = io.WriteString(w, page)
			}))
			defer srv.Close()
			if _, err := runTestCLICmd(t, srv.URL, "version", "--agent"); err != nil {
				t.Fatal(err)
			}
			db := listTestStore(t)
			for _, key := range []string{"DEMO-1", "DEMO-2"} {
				if _, _, err := db.UpsertListBatch("comment", strings.Replace(commentPath, "DEMO-1", key, 1), []json.RawMessage{[]byte(`{"id":"1","body":"old"}`), []byte(`{"id":"9","body":"keep"}`)}); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"issue", "comment", "get", "DEMO-1", "--agent", "--no-cache", "--data-source", "live"}
			if len(tc.pages) > 1 {
				args = append(args, "--all")
			}
			if tc.name == "offset" {
				args = append(args, "--start-at", "2")
			}
			if _, err := runConfiguredCLI(t, args...); (err != nil) != (tc.name == "failed") {
				t.Fatalf("live error %v", err)
			}
			localComments(t, "DEMO-1", tc.want...)
			localComments(t, "DEMO-2", "old", "keep")
			if _, err := runConfiguredCLI(t, "issue", "comment", "get", "DEMO-3", "--data-source", "local", "--json"); err == nil {
				t.Error("unknown list looked cached")
			}
		})
	}
}

func TestListFreshnessComment(t *testing.T) {
	var reject atomic.Bool
	reject.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/rest/api/3/comment/list":
			fmt.Fprint(w, `{"startAt":0,"maxResults":100,"total":1,"values":[{"id":"1","body":"lookup"}]}`)
		case r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/1") && reject.Swap(false):
			http.Error(w, "denied", 403)
		case r.Method == "DELETE":
			w.WriteHeader(204)
		case r.Method == "PUT":
			fmt.Fprint(w, `{"id":"1","body":"edit"}`)
		case r.Method == "POST":
			fmt.Fprint(w, `{"id":"2","body":"added"}`)
		case strings.HasSuffix(r.URL.Path, "/1"):
			fmt.Fprint(w, `{"id":"1","body":"detail"}`)
		default:
			fmt.Fprint(w, `{"startAt":0,"maxResults":100,"total":1,"comments":[{"id":"1","body":"old"}]}`)
		}
	}))
	defer srv.Close()
	if _, err := runTestCLICmd(t, srv.URL, "issue", "comment", "get", "DEMO-1", "--agent", "--no-cache"); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		if _, err := runConfiguredCLI(t, append(args, "--agent", "--no-cache")...); err != nil {
			t.Fatal(err)
		}
	}
	run("issue", "comment", "update", "DEMO-1", "1", "--body", "edit", "--dry-run")
	localComments(t, "DEMO-1", "old")
	run("issue", "comment", "update", "DEMO-1", "1", "--body", "edit")
	localComments(t, "DEMO-1", "edit")
	run("issue", "comment", "add", "DEMO-1", "--body", "added")
	localComments(t, "DEMO-1", "edit", "added")
	run("issue", "comment", "get-issue", "DEMO-1", "1")
	localComments(t, "DEMO-1", "detail", "added")
	run("comment", "--ids", "[1]")
	localComments(t, "DEMO-1", "lookup", "added")
	if _, err := runConfiguredCLI(t, "issue", "comment", "delete", "DEMO-1", "1", "--agent"); err == nil {
		t.Fatal("expected failed delete")
	}
	localComments(t, "DEMO-1", "lookup", "added")
	run("issue", "comment", "delete", "DEMO-1", "1")
	localComments(t, "DEMO-1", "added")
	run("issue", "comment", "delete", "DEMO-1", "2")
	localComments(t, "DEMO-1")
}

func TestListFreshnessPartialPages(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") != "" {
			fmt.Fprint(w, `{"startAt":0,"maxResults":1,"total":0,"comments":[]}`)
			return
		}
		n, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
		fmt.Fprintf(w, `{"startAt":%d,"maxResults":1,"total":%d,"comments":[{"id":"%d"}]}`, n, paginatedGetMaxPages+1, n)
	}))
	defer srv.Close()
	c := client.New(&config.Config{BaseURL: srv.URL}, 0, 0)
	db := listTestStore(t)
	if _, _, err := db.UpsertListBatch("comment", commentPath, []json.RawMessage{[]byte(`{"id":"saved"}`)}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		state string
		want  int
	}{{"open", 1}, {"", paginatedGetMaxPages + 1}} {
		_, _, err := resolvePaginatedRead(t.Context(), c, &rootFlags{dataSource: "live"}, "comment", commentPath, map[string]string{"startAt": "0", "state": tc.state}, nil, true, "", "offset", "maxResults", "", "", io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := db.ListByPath(commentPath)
		if err != nil || len(rows) != tc.want || !strings.Contains(string(rows[0]), "saved") {
			t.Fatalf("lost saved comment, %d rows, %v", len(rows), err)
		}
	}
}

func TestListFreshnessAgeHint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	db := listTestStore(t)
	if _, _, err := db.RefreshList("comment", commentPath, []json.RawMessage{}); err != nil {
		t.Fatal(err)
	}
	check := func(maxAge time.Duration, want bool) {
		t.Helper()
		var hint strings.Builder
		_, _, err := resolveLocal(t.Context(), &rootFlags{maxAge: maxAge}, &hint, "comment", true, commentPath, nil, "user_requested")
		if err != nil || strings.Contains(hint.String(), "--max-age") != want || (!want && hint.Len() != 0) {
			t.Errorf("maxAge=%v, hint=%q, error=%v", maxAge, hint.String(), err)
		}
	}
	check(time.Minute, false)
	if err := db.SaveSyncState("comment", "", 1); err != nil {
		t.Fatal(err)
	}
	check(time.Hour, false)
	if _, err := db.DB().Exec("UPDATE sync_state SET last_synced_at=? WHERE resource_type='comment'", time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	check(time.Hour, true)
	check(0, false)
}
