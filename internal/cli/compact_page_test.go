package cli

import (
	"encoding/json"
	"reflect"
	"testing"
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
