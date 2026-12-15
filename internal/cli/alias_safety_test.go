package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// KEEN-63: the generator names every PUT command "update", every POST "create"
// and every DELETE "delete", whatever the endpoint does. `keen issue update`
// ran Jira's bulk archive (up to 1000 issues).

func TestIssueUpdateIsNotArchive(t *testing.T) {
	root := newRootCmd(&rootFlags{})
	c, _, _ := root.Find([]string{"issue", "update"})
	if c != nil && c.Name() == "archive" {
		t.Fatal("keen issue update runs keen issue archive")
	}
	if c, _, err := root.Find([]string{"issue", "archive"}); err != nil || c.Name() != "archive" {
		t.Fatalf("keen issue archive no longer resolves: %v", err)
	}
	if c, _, err := root.Find([]string{"issue", "edit"}); err != nil || c.Name() != "edit" {
		t.Fatalf("keen issue edit no longer resolves: %v", err)
	}
}

// A command that changes something answers only to its own name and to
// aliases that are part of that name.
func TestNoWriteCommandAnswersToAnotherVerb(t *testing.T) {
	root := newRootCmd(&rootFlags{})
	writes := 0
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if m := c.Annotations["pp:method"]; m != "" && m != "GET" {
			writes++
			for _, a := range c.Aliases {
				if !strings.Contains(c.Name(), a) {
					t.Errorf("%q (%s) answers to %q", c.CommandPath(), m, a)
				}
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	if writes < 100 {
		t.Fatalf("walked %d write commands, want the whole generated tree", writes)
	}
}

// Read commands keep their aliases: `get` and `list` cannot change anything.
func TestReadAliasesStay(t *testing.T) {
	root := newRootCmd(&rootFlags{})
	kept := 0
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Annotations["pp:method"] == "GET" {
			kept += len(c.Aliases)
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	if kept == 0 {
		t.Fatal("read commands lost their aliases")
	}
}
