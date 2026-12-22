package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"keen/internal/store"
)

func TestCompactFieldsKeepsPagePayload(t *testing.T) {
	const page = `{"startAt":0,"maxResults":100,"total":2,"comments":[{"id":"1","body":"first"},{"id":"2","body":"second"}]}`
	for _, tc := range []struct{ name, input, want string }{
		{"comments", page, page},
		{
			"empty page",
			`{"startAt":0,"maxResults":100,"total":0,"attachments":[],"description":"metadata"}`,
			`{"startAt":0,"maxResults":100,"total":0,"attachments":[]}`,
		},
		{
			"single issue",
			`{"key":"PROJ-42","description":"details","comments":[{"id":"1"}],"attachments":[{"id":"2"}]}`,
			`{"key":"PROJ-42"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := compactFields(json.RawMessage(tc.input))
			var got, want map[string]any
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %s, want %s", out, tc.want)
			}
		})
	}
}

func runTestCLICmd(t *testing.T, serverURL string, args ...string) (string, error) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("JIRA_CLOUD_PLATFORM_URL", serverURL)
	t.Setenv("JIRA_CLOUD_PLATFORM_USERNAME", "agent@example.com")
	t.Setenv("JIRA_CLOUD_PLATFORM_PASSWORD", "test-token")

	// Write a minimal auth.json inside the isolated HOME so config.Load succeeds
	// without touching any external config or credentials.
	cfgDir := filepath.Join(home, ".config", "keen")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	authJSON := `{"base_url":"` + serverURL + `","username":"agent@example.com","password":"test-token"}`
	if err := os.WriteFile(filepath.Join(cfgDir, "auth.json"), []byte(authJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	return runConfiguredCLI(t, args...)
}

func runConfiguredCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	defer setCompactContextFromCmd(nil) // no per-command state outlives the command
	var flags rootFlags
	root := newRootCmd(&flags)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestCompactCommentListAllAgent(t *testing.T) {
	const page1 = `{
		"startAt": 0,
		"maxResults": 1,
		"total": 2,
		"comments": [{
			"id": "10000",
			"self": "https://example.atlassian.net/rest/api/3/issue/10010/comment/10000",
			"author": {"accountId": "acc-1", "displayName": "Mia Krystof", "active": true},
			"body": {"type": "doc", "version": 1, "content": [{"type": "paragraph", "content": [{"type": "text", "text": "First comment body"}]}]},
			"created": "2026-01-17T12:34:00.000+0000",
			"updated": "2026-01-17T12:34:00.000+0000",
			"updateAuthor": {"accountId": "acc-1", "displayName": "Mia Krystof"},
			"jsdPublic": true
		}]
	}`
	const page2 = `{
		"startAt": 1,
		"maxResults": 1,
		"total": 2,
		"comments": [{
			"id": "10001",
			"self": "https://example.atlassian.net/rest/api/3/issue/10010/comment/10001",
			"author": {"accountId": "acc-2", "displayName": "Sam Rivera", "active": true},
			"body": {"type": "doc", "version": 1, "content": [{"type": "paragraph", "content": [{"type": "text", "text": "Second comment body"}]}]},
			"created": "2026-01-18T09:00:00.000+0000",
			"updated": "2026-01-18T09:00:00.000+0000",
			"updateAuthor": {"accountId": "acc-2", "displayName": "Sam Rivera"},
			"jsdPublic": true
		}]
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("startAt") == "1" {
			_, _ = w.Write([]byte(page2))
			return
		}
		_, _ = w.Write([]byte(page1))
	}))
	defer srv.Close()

	stdout, err := runTestCLICmd(t, srv.URL, "issue", "comment", "get", "PROJ-42", "--all", "--agent", "--no-cache")
	if err != nil {
		t.Fatalf("command failed: %v", err)
	}

	var env struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("unmarshal stdout: %v\nstdout=%s", err, stdout)
	}
	if len(env.Results) != 2 {
		t.Fatalf("got %d comments, want 2; stdout=%s", len(env.Results), stdout)
	}
	for i, wantID := range []string{"10000", "10001"} {
		c := env.Results[i]
		if c["id"] != wantID {
			t.Errorf("comment[%d].id = %v, want %s", i, c["id"], wantID)
		}
		if _, ok := c["author"].(map[string]any); !ok {
			t.Errorf("comment[%d] missing author object: %v", i, c)
		}
		if c["created"] == nil || c["created"] == "" {
			t.Errorf("comment[%d] missing created: %v", i, c)
		}
		if _, ok := c["body"].(map[string]any); !ok {
			t.Errorf("comment[%d] missing body: %v", i, c)
		}
	}

	// Non-comment lists must remain unchanged (verbose description/body and objects still dropped).
	nonComment := `[{"id":"1","name":"Alpha","description":"long text","body":"verbose","extra":{"nested":true}},{"id":"2","name":"Beta","description":"long text 2","body":"verbose 2","extra":{"nested":false}}]`
	out := compactFields(json.RawMessage(nonComment))
	var got []map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	for i, item := range got {
		if _, hasBody := item["body"]; hasBody {
			t.Errorf("non-comment item[%d] unexpectedly kept body: %s", i, out)
		}
		if _, hasDesc := item["description"]; hasDesc {
			t.Errorf("non-comment item[%d] unexpectedly kept description: %s", i, out)
		}
		if _, hasExtra := item["extra"]; hasExtra {
			t.Errorf("non-comment item[%d] unexpectedly kept nested object: %s", i, out)
		}
	}
}

func TestCompactServiceDeskExpandAgent(t *testing.T) {
	const requestResp = `{
		"_expands": ["participant", "status", "attachment", "comment"],
		"issueId": "107001",
		"issueKey": "HELPDESK-1",
		"summary": "Request JSD help via REST",
		"comments": {
			"_expands": [],
			"size": 1,
			"start": 0,
			"limit": 50,
			"isLastPage": true,
			"values": [{"id": "1000", "body": "Expanded comment body", "public": true}]
		},
		"attachments": {
			"_expands": [],
			"size": 1,
			"start": 0,
			"limit": 50,
			"isLastPage": true,
			"values": [{"filename": "error.log", "mimeType": "text/plain"}]
		}
	}`

	const commentResp = `{
		"_expands": ["attachment", "renderedBody"],
		"id": "1000",
		"body": "See attached log",
		"public": true,
		"attachments": {
			"_expands": [],
			"size": 1,
			"start": 0,
			"limit": 50,
			"isLastPage": true,
			"values": [{"filename": "error.log", "mimeType": "text/plain"}]
		}
	}`

	const createAttachResp = `{
		"comment": {
			"id": "1001",
			"body": "Please find the screenshot attached.",
			"public": true
		},
		"attachments": {
			"_expands": [],
			"size": 1,
			"start": 0,
			"limit": 50,
			"isLastPage": true,
			"values": [{"filename": "screenshot.png", "mimeType": "image/png"}]
		}
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/servicedeskapi/request/HELPDESK-1/attachment":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(createAttachResp))
		case r.URL.Path == "/rest/servicedeskapi/request/HELPDESK-1/comment/1000":
			_, _ = w.Write([]byte(commentResp))
		case r.URL.Path == "/rest/servicedeskapi/request/HELPDESK-1":
			_, _ = w.Write([]byte(requestResp))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Run("get-customer-request with --expand comment keeps comments only", func(t *testing.T) {
		stdout, err := runTestCLICmd(t, srv.URL, "servicedeskapi", "get-customer-request-by-id-or-key", "HELPDESK-1", "--expand", "comment", "--agent", "--no-cache")
		if err != nil {
			t.Fatalf("command failed: %v", err)
		}
		var env struct {
			Results map[string]any `json:"results"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("unmarshal: %v\nstdout=%s", err, stdout)
		}
		if _, ok := env.Results["comments"].(map[string]any); !ok {
			t.Errorf("expected expanded comments to survive --agent, got: %s", stdout)
		}
		if _, ok := env.Results["attachments"]; ok {
			t.Errorf("unrequested attachments should still be dropped, got: %s", stdout)
		}
	})

	t.Run("get-customer-request without --expand drops comments and attachments", func(t *testing.T) {
		stdout, err := runTestCLICmd(t, srv.URL, "servicedeskapi", "get-customer-request-by-id-or-key", "HELPDESK-1", "--agent", "--no-cache")
		if err != nil {
			t.Fatalf("command failed: %v", err)
		}
		var env struct {
			Results map[string]any `json:"results"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("unmarshal: %v\nstdout=%s", err, stdout)
		}
		if _, ok := env.Results["comments"]; ok {
			t.Errorf("without --expand, comments should be dropped, got: %s", stdout)
		}
		if _, ok := env.Results["attachments"]; ok {
			t.Errorf("without --expand, attachments should be dropped, got: %s", stdout)
		}
	})

	t.Run("get-request-comment-by-id with --expand attachment keeps attachments", func(t *testing.T) {
		stdout, err := runTestCLICmd(t, srv.URL, "servicedeskapi", "get-request-comment-by-id", "HELPDESK-1", "1000", "--expand", "attachment", "--agent", "--no-cache")
		if err != nil {
			t.Fatalf("command failed: %v", err)
		}
		var env struct {
			Results map[string]any `json:"results"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("unmarshal: %v\nstdout=%s", err, stdout)
		}
		if _, ok := env.Results["attachments"].(map[string]any); !ok {
			t.Errorf("expected expanded attachments to survive --agent, got: %s", stdout)
		}
	})

	t.Run("get-request-comment-by-id without --expand drops attachments", func(t *testing.T) {
		stdout, err := runTestCLICmd(t, srv.URL, "servicedeskapi", "get-request-comment-by-id", "HELPDESK-1", "1000", "--agent", "--no-cache")
		if err != nil {
			t.Fatalf("command failed: %v", err)
		}
		var env struct {
			Results map[string]any `json:"results"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("unmarshal: %v\nstdout=%s", err, stdout)
		}
		if _, ok := env.Results["attachments"]; ok {
			t.Errorf("without --expand, attachments should be dropped, got: %s", stdout)
		}
	})

	t.Run("create-comment-with-attachment keeps attachments in --agent", func(t *testing.T) {
		stdout, err := runTestCLICmd(t, srv.URL, "servicedeskapi", "create-comment-with-attachment", "HELPDESK-1", "--public", "--additional-comment-body", "Attached", "--temporary-attachment-ids", `["tmp-1"]`, "--agent")
		if err != nil {
			t.Fatalf("command failed: %v", err)
		}
		var env struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("unmarshal: %v\nstdout=%s", err, stdout)
		}
		if _, ok := env.Data["attachments"].(map[string]any); !ok {
			t.Errorf("expected create-comment-with-attachment attachments to survive --agent, got: %s", stdout)
		}
		if _, ok := env.Data["comment"].(map[string]any); !ok {
			t.Errorf("expected comment to survive --agent, got: %s", stdout)
		}
	})
}

func TestWriteThroughCacheCommentPage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	const commentPage = `{
		"startAt": 0,
		"maxResults": 100,
		"total": 2,
		"comments": [
			{"id": "10000", "body": {"type": "doc", "version": 1, "content": []}, "created": "2026-01-17T12:34:00.000+0000"},
			{"id": "10001", "body": {"type": "doc", "version": 1, "content": []}, "created": "2026-01-18T12:34:00.000+0000"}
		]
	}`
	const emptyCommentPage = `{"startAt": 0, "maxResults": 100, "total": 0, "comments": []}`

	checkCacheWarnings(t, func() {
		writeThroughCache(context.Background(), "comment", json.RawMessage(commentPage))
		writeThroughCache(context.Background(), "comment", json.RawMessage(emptyCommentPage))
	})

	db, err := store.OpenWithContext(context.Background(), defaultDBPath("keen"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()

	rows, err := db.List("comment", 10)
	if err != nil {
		t.Fatalf("list stored comments: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("stored %d comments, want 2", len(rows))
	}
	for _, id := range []string{"10000", "10001"} {
		if _, err := db.Get("comment", id); err != nil {
			t.Errorf("expected comment %s to be stored: %v", id, err)
		}
	}
}

func TestCompactFieldsRealJiraIssueShape(t *testing.T) {
	// Real Jira v3 /rest/api/3/issue/{issueIdOrKey} response shape (see specs/jira-platform.json):
	// description, comment, and attachment live under fields, not at the top level.
	const realIssue = `{
		"id": "10002",
		"self": "https://example.atlassian.net/rest/api/3/issue/10002",
		"key": "PROJ-42",
		"fields": {
			"summary": "Keep requested details in agent output",
			"status": {"name": "In Progress"},
			"description": {
				"type": "doc",
				"version": 1,
				"content": [{"type": "paragraph", "content": [{"type": "text", "text": "Detailed issue description"}]}]
			},
			"comment": {
				"startAt": 0,
				"maxResults": 1,
				"total": 1,
				"comments": [{"id": "10000", "body": {"type": "doc", "version": 1, "content": []}}]
			},
			"attachment": [
				{"id": "10000", "filename": "picture.jpg", "mimeType": "image/jpeg", "size": 23123}
			],
			"project": {"id": "10000", "key": "PROJ", "name": "Example"}
		}
	}`

	out := compactFields(json.RawMessage(realIssue))
	var got, want map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(realIssue), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("compactFields changed real Jira issue shape:\ngot:  %s\nwant: %s", out, realIssue)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(realIssue))
	}))
	defer srv.Close()

	stdout, err := runTestCLICmd(t, srv.URL, "get", "PROJ-42", "--agent", "--no-cache")
	if err != nil {
		t.Fatalf("keen get PROJ-42 --agent failed: %v", err)
	}
	var env struct {
		Results map[string]any `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("unmarshal stdout: %v\nstdout=%s", err, stdout)
	}
	if !reflect.DeepEqual(env.Results, want) {
		t.Errorf("keen get PROJ-42 --agent changed real Jira issue output:\ngot:  %v\nwant: %v", env.Results, want)
	}
}

func TestCompactExpandParsing(t *testing.T) {
	t.Cleanup(func() { setCompactContextFromCmd(nil) })
	for _, tc := range []struct {
		expand string
		keep   []string
		drop   []string
	}{
		{"comment,attachment", []string{"comments", "attachments"}, []string{"description"}},
		{"comment.attachment", []string{"comments"}, []string{"attachments"}},
		{" Description ", []string{"description", "Description"}, []string{"comments"}},
		{`["comment","renderedFields"]`, []string{"comments", "renderedFields"}, []string{"attachments"}},
		{`"changelog,attachment"`, []string{"changelog", "attachments"}, []string{"comments"}},
		{"all", []string{"comments", "attachments", "description", "projects"}, nil},
		{"", nil, []string{"comments", "attachments", "description"}},
	} {
		cmd := &cobra.Command{Use: "x"}
		cmd.Flags().String("expand", "", "")
		_ = cmd.Flags().Set("expand", tc.expand)
		setCompactContextFromCmd(cmd)
		for _, k := range tc.keep {
			if !isExpandedField(k) {
				t.Errorf("--expand %q: %s should be kept", tc.expand, k)
			}
		}
		for _, k := range tc.drop {
			if isExpandedField(k) {
				t.Errorf("--expand %q: %s should not be kept", tc.expand, k)
			}
		}
	}
}

func TestCompactServiceDeskExpandAllAgent(t *testing.T) {
	const requests = `{"size":2,"start":0,"limit":50,"isLastPage":true,"values":[
		{"issueId":"1","issueKey":"HD-1","comments":{"values":[{"id":"9","body":"hi"}]},"attachments":{"values":[{"filename":"a.log"}]}},
		{"issueId":"2","issueKey":"HD-2","comments":{"values":[]},"attachments":{"values":[]}}]}`
	const comments = `{"size":2,"start":0,"limit":50,"isLastPage":true,"values":[
		{"id":"10","body":"one","public":true,"created":{"iso8601":"2026-01-01T00:00:00+0000"},"attachments":{"values":[{"filename":"x.png"}]}},
		{"id":"11","body":"two","public":true,"created":{"iso8601":"2026-01-02T00:00:00+0000"},"attachments":{"values":[]}}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/servicedeskapi/request":
			_, _ = w.Write([]byte(requests))
		case "/rest/servicedeskapi/request/HD-1/comment":
			_, _ = w.Write([]byte(comments))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	items := func(t *testing.T, args ...string) []map[string]any {
		t.Helper()
		stdout, err := runTestCLICmd(t, srv.URL, args...)
		if err != nil {
			t.Fatalf("command failed: %v", err)
		}
		var env struct {
			Results []map[string]any `json:"results"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil || len(env.Results) != 2 {
			t.Fatalf("want 2 results, got %v: %s", err, stdout)
		}
		return env.Results
	}

	t.Run("requests with --expand keep comments and attachments", func(t *testing.T) {
		for _, it := range items(t, "servicedeskapi", "get-customer-requests", "--expand", "comment,attachment", "--all", "--agent", "--no-cache") {
			if it["comments"] == nil || it["attachments"] == nil {
				t.Errorf("expanded fields dropped: %v", it)
			}
		}
	})
	t.Run("requests without --expand drop them", func(t *testing.T) {
		for _, it := range items(t, "servicedeskapi", "get-customer-requests", "--all", "--agent", "--no-cache") {
			if it["comments"] != nil || it["attachments"] != nil {
				t.Errorf("unrequested fields kept: %v", it)
			}
		}
	})
	t.Run("request comments with --expand keep body and attachments", func(t *testing.T) {
		for _, it := range items(t, "servicedeskapi", "get-request-comments", "HD-1", "--expand", "attachment", "--all", "--agent", "--no-cache") {
			if it["body"] == nil || it["attachments"] == nil {
				t.Errorf("body or expanded attachments dropped: %v", it)
			}
		}
	})
	t.Run("request comments without --expand keep body, drop attachments", func(t *testing.T) {
		for _, it := range items(t, "servicedeskapi", "get-request-comments", "HD-1", "--all", "--agent", "--no-cache") {
			if it["body"] == nil || it["created"] == nil || it["attachments"] != nil {
				t.Errorf("want body and created, no attachments: %v", it)
			}
		}
	})
}

func checkCacheWarnings(t *testing.T, write func()) {
	t.Helper()
	// Capture os.Stderr to verify no skipped-items warning is printed.
	origStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	os.Stderr = w
	func() {
		defer func() {
			_ = w.Close()
			os.Stderr = origStderr
		}()
		write()
	}()

	stderrBytes, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	stderrStr := string(stderrBytes)
	if strings.Contains(stderrStr, "skipped") || strings.Contains(stderrStr, "no extractable ID") {
		t.Errorf("unexpected stderr warning storing page: %q", stderrStr)
	}
}
