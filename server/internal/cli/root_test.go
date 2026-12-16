package cli

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestNewDefaultCommands(t *testing.T) {
	root := New()
	found := map[string]bool{}
	for _, cmd := range root.Commands() {
		found[cmd.Name()] = true
	}
	if !found["serve"] {
		t.Fatal("serve command missing from the default CLI")
	}
}

func TestNewWithCommands(t *testing.T) {
	extra := &cobra.Command{Use: "extension-helper", Hidden: true}
	root := New(WithCommands(extra), WithServeOptions())
	found := false
	for _, cmd := range root.Commands() {
		if cmd.Name() == "extension-helper" {
			found = true
		}
	}
	if !found {
		t.Fatal("extension helper command not registered on the CLI root")
	}
}
