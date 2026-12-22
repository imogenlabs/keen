package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestCLIInputFields(t *testing.T) {
	requests := make(chan []string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Fields []string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body.Fields
		_, _ = io.WriteString(w, `{"issues":[]}`)
	}))
	defer srv.Close()
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"find-issues", "--fields", "summary, status,customfield_123"}, []string{"summary", "status", "customfield_123"}},
		{[]string{"fi", "--fields", "summary"}, []string{"summary"}},
		{[]string{"issue", "bulk-fetch", "--issue-ids-or-keys", `["PROJ-42"]`, "--fields", "*all,-comment"}, []string{"*all", "-comment"}},
		{[]string{"find-issues", "--fields", `["summary","status"]`}, []string{"summary", "status"}},
		{[]string{"find-issues"}, []string{"key", "summary", "status", "priority", "issuetype", "project"}},
	} {
		if _, err := runTestCLICmd(t, srv.URL, append(tc.args, "--agent")...); err != nil {
			t.Errorf("%v: %v", tc.args, err)
			continue
		}
		select {
		case got := <-requests:
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("%v sent %v, want %v", tc.args, got, tc.want)
			}
		default:
			t.Errorf("%v sent no request", tc.args)
		}
	}
	for _, bad := range []string{"summary,,status", `["summary"`, `{"summary":"value"}`, `["status",null]`, " "} {
		if _, err := runTestCLICmd(t, srv.URL, "find-issues", "--fields", bad, "--dry-run", "--agent"); err == nil || !strings.Contains(err.Error(), "--fields") {
			t.Errorf("invalid fields %q: %v", bad, err)
		}
	}
}

func TestCLIInputBoardID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/agile/1.0/board/42/sprint" || r.URL.Query().Get("state") != "active" {
			t.Errorf("unexpected request %s", r.URL)
		}
		_, _ = io.WriteString(w, `{"values":[{"id":123}],"isLast":true}`)
	}))
	defer srv.Close()
	for _, args := range [][]string{
		{"agile", "get-all-sprints", "--board-id", "42"}, {"sprints", "--board-id=42"},
		{"agile", "get-all-sprints", "42"}, {"sprints", "42"},
	} {
		out, err := runTestCLICmd(t, srv.URL, append(args, "--state", "active", "--agent")...)
		if err != nil || !strings.Contains(out, "123") {
			t.Errorf("%v: %v, output %s", args, err, out)
		}
	}
	for _, args := range [][]string{{"sprints", "42", "--board-id", "43"}, {"sprints", "--board-id="}, {"sprints", "42", "43"}} {
		if _, err := runTestCLICmd(t, srv.URL, append(args, "--agent", "--dry-run")...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestCLIInputContextWarnings(t *testing.T) {
	jira := contextJira()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := jira[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, data)
	}))
	defer srv.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	for _, key := range []string{"JIRA_PP_CLI_CONFIG", "KEEN_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"} {
		t.Setenv(key, "")
	}
	t.Setenv("JIRA_CLOUD_PLATFORM_URL", srv.URL)
	t.Setenv("JIRA_CLOUD_PLATFORM_USERNAME", "fixture")
	t.Setenv("JIRA_CLOUD_PLATFORM_PASSWORD", "fixture")
	defer setCompactContextFromCmd(nil)
	for _, args := range [][]string{{"--json"}, {"--agent"}, {"--agent", "--select", "issue"}, nil} {
		var out, diag bytes.Buffer
		root := newRootCmd(&rootFlags{})
		root.SetOut(&out)
		root.SetErr(&diag)
		root.SetArgs(append([]string{"context", "PROJ-7", "--org", "example"}, args...))
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if err := flushOutputSummary(&out); err != nil {
			t.Fatal(err)
		}
		if len(args) == 0 {
			if !strings.Contains(diag.String(), "no GitHub token") {
				t.Errorf("missing human warning: %s", diag.String())
			}
			continue
		}
		var b struct {
			Warnings []string
			Issue    struct{ Key string }
		}
		if err := json.Unmarshal(out.Bytes(), &b); err != nil || b.Issue.Key != "PROJ-7" {
			t.Fatalf("context JSON: %v %s", err, out.String())
		}
		if diag.Len() != 0 {
			t.Errorf("%v: unexpected stderr: %s", args, diag.String())
		}
		if strings.Contains(strings.Join(b.Warnings, " "), "no GitHub token") != (len(args) == 1) {
			t.Errorf("%v warnings: %v", args, b.Warnings)
		}
	}
}

func TestCLIInputEmptyContextWarnings(t *testing.T) {
	bundle, err := buildContext(t.Context(), contextJira(), nil, "PROJ-42", 8000)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	flags := &rootFlags{asJSON: true, selectFields: "issue,comments,budget,warnings"}
	if err := printContextJSON(&out, bundle, flags); err != nil {
		t.Fatal(err)
	}
	if err := flushOutputSummary(&out); err != nil {
		t.Fatal(err)
	}
	var b ctxBundle
	if err := json.Unmarshal(out.Bytes(), &b); err != nil || b.Issue.Key != "PROJ-42" || len(b.Comments) != 4 || b.Warnings == nil || len(b.Warnings) != 0 {
		t.Fatalf("expected selected comments and an empty warnings array, got %d comments, warnings %#v, error %v", len(b.Comments), b.Warnings, err)
	}
}
