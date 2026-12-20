package cli

import (
	"encoding/json"
	"fmt"
	"strings"
)

const issueFieldsHelp = `Fields to return, as comma-separated names (summary,status) or a JSON array (["summary","status"]).`

// Only issue reads send field names. Writes use --fields for a JSON object.
func parseIssueFields(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	var fields []string
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			return nil, usageErr(fmt.Errorf("--fields expects a JSON array of field names: %w", err))
		}
	} else {
		if strings.ContainsAny(raw, `{}"`) {
			return nil, usageErr(fmt.Errorf("--fields expects comma-separated names or a JSON array"))
		}
		fields = strings.Split(raw, ",")
	}
	for i, field := range fields {
		fields[i] = strings.TrimSpace(field)
		if fields[i] == "" {
			return nil, usageErr(fmt.Errorf("--fields contains an empty field name"))
		}
	}
	return fields, nil
}
