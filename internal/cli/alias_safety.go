package cli

import (
	"strings"

	"github.com/spf13/cobra"
)

// KEEN-63. The generator gives each command an alias from its HTTP method:
// "update" for every PUT, "create" for every POST, "delete" for every DELETE,
// whatever the endpoint does. So `keen issue update` ran Jira's bulk archive
// (up to 1000 issues), and 182 commands that change something answered to the
// name of a different action. A command that changes something now answers
// only to its own name and to aliases that are part of that name. Read
// commands keep theirs ("get", "list"): they cannot change anything.
//
// Hand-written, so a regeneration keeps it: newRootCmd calls it once every
// command is added.
func dropMisleadingWriteAliases(c *cobra.Command) {
	if m := c.Annotations["pp:method"]; m != "" && m != "GET" {
		kept := make([]string, 0, len(c.Aliases))
		for _, a := range c.Aliases {
			if strings.Contains(c.Name(), a) {
				kept = append(kept, a)
			}
		}
		c.Aliases = kept
	}
	for _, sub := range c.Commands() {
		dropMisleadingWriteAliases(sub)
	}
}
