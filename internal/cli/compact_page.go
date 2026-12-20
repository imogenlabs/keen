package cli

import (
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"
)

// compactContext holds per-command state for compactFields so fields the user
// explicitly requested (such as --expand values) survive --agent / --compact.
var compactContext struct {
	expand   map[string]bool
	endpoint string
}

// trackCompactContext hooks PersistentPreRunE to record the active command's
// --expand flag and endpoint annotation before RunE executes.
func trackCompactContext(rootCmd *cobra.Command) {
	pre := rootCmd.PersistentPreRunE
	rootCmd.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		setCompactContextFromCmd(nil) // clear any earlier command's state first
		if pre != nil {
			if err := pre(cmd, args); err != nil {
				return err
			}
		}
		setCompactContextFromCmd(cmd)
		return nil
	}
}

func setCompactContextFromCmd(cmd *cobra.Command) {
	compactContext.expand = nil
	compactContext.endpoint = ""
	if cmd == nil {
		return
	}
	compactContext.endpoint = cmd.Annotations["pp:endpoint"]
	f := cmd.Flags().Lookup("expand")
	if f == nil {
		return
	}
	raw := strings.TrimSpace(f.Value.String())
	if raw == "" {
		return
	}
	// Some commands take --expand as JSON: a list ["a","b"] or a string "a,b".
	parts := strings.Split(raw, ",")
	var list []string
	var one string
	if json.Unmarshal([]byte(raw), &list) == nil {
		parts = list
	} else if json.Unmarshal([]byte(raw), &one) == nil {
		parts = strings.Split(one, ",")
	}
	expanded := map[string]bool{}
	for _, part := range parts {
		part = strings.ToLower(strings.TrimSpace(part))
		if part == "" {
			continue
		}
		expanded[part] = true
		if dot := strings.IndexByte(part, '.'); dot > 0 {
			expanded[part[:dot]] = true
		}
	}
	if len(expanded) > 0 {
		compactContext.expand = expanded
	}
}

func isExpandedField(key string) bool {
	if len(compactContext.expand) == 0 {
		return false
	}
	if compactContext.expand["all"] { // some Jira endpoints take --expand all
		return true
	}
	lower := strings.ToLower(key)
	if compactContext.expand[lower] {
		return true
	}
	// Service Desk --expand uses singular names (comment, attachment) while
	// the expanded JSON response fields are plural (comments, attachments).
	if strings.HasSuffix(lower, "s") && compactContext.expand[strings.TrimSuffix(lower, "s")] {
		return true
	}
	return false
}

// On a Jira page, an array such as comments is the requested list.
// On a single issue the same field is optional metadata.
func isPageArray(obj map[string]any, value any) bool {
	_, array := value.([]any)
	_, start := obj["startAt"].(float64)
	_, limit := obj["maxResults"].(float64)
	return array && start && limit
}

// keepCompactObjectField decides whether a top-level key survives
// compactObjectFields. Fields outside the verbose blocklist always survive;
// blocked fields survive when they are a paged array payload, were explicitly
// requested via --expand, or are the attachment payload of
// servicedeskapi.create-comment-with-attachment.
func keepCompactObjectField(obj map[string]any, key string, value any) bool {
	if !compactVerboseObjectFields[key] {
		return true
	}
	if isPageArray(obj, value) {
		return true
	}
	if isExpandedField(key) {
		return true
	}
	if compactContext.endpoint == "servicedeskapi.create-comment-with-attachment" && key == "attachments" {
		return true
	}
	return false
}

// Endpoint identity survives flattening even when an attachment-only comment
// has no body or Confluence supplies a version instead of a creation date.
func isCommentList(items []map[string]any) bool {
	switch compactContext.endpoint {
	case "comment.get", "comment.get-by-ids", "servicedeskapi.get-request-comments",
		"children.get-footer-comment", "children.get-inline-comment":
		return true
	}
	if strings.HasPrefix(compactContext.endpoint, "footer-comments.") ||
		strings.HasPrefix(compactContext.endpoint, "inline-comments.") {
		return true
	}
	// Keep the existing fallback for unannotated results.
	if len(items) == 0 {
		return false
	}
	for _, item := range items {
		if _, ok := item["id"]; !ok {
			return false
		}
		if _, ok := item["body"]; !ok {
			return false
		}
		if _, ok := item["created"]; !ok {
			return false
		}
	}
	return true
}

// keepRequestedListFields adds to keepFields what the user asked for in a
// flattened list (--all, or a list response): comment author, created and body,
// and any field named in --expand.
func keepRequestedListFields(items []map[string]any, keepFields map[string]bool) {
	if isCommentList(items) {
		keepFields["author"] = true
		keepFields["body"] = true
		keepFields["created"] = true
	}
	for _, item := range items {
		for k := range item {
			if isExpandedField(k) {
				keepFields[k] = true
			}
		}
	}
}

// A flattened list has lost its wrapper. Translate only expansions that name
// the array actually being flattened, leaving ordinary dotted paths alone.
func expandListItems(wrapper string) {
	for field := range compactContext.expand {
		if rest, ok := strings.CutPrefix(field, strings.ToLower(wrapper)+"."); ok {
			key, _, _ := strings.Cut(rest, ".")
			compactContext.expand[key] = true
		}
	}
}
