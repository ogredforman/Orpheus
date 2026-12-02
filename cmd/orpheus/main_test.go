package main

import (
	"strings"
	"testing"
)

func TestNoTokenMessage(t *testing.T) {
	for _, want := range []string{"DISCORD_TOKEN", "orpheus.env", "Docker", "SELF-HOSTING.md#setup"} {
		if !strings.Contains(noTokenMessage, want) {
			t.Errorf("message %q lacks %q", noTokenMessage, want)
		}
	}
}
