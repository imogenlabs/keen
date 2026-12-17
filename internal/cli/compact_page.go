package cli

// On a Jira page, an array such as comments is the requested list.
// On a single issue the same field is optional metadata.
func isPageArray(obj map[string]any, value any) bool {
	_, array := value.([]any)
	_, start := obj["startAt"].(float64)
	_, limit := obj["maxResults"].(float64)
	return array && start && limit
}
