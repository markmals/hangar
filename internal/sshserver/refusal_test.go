package sshserver

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestOnlyTheAPICommandWithoutATerminalIsEverServed(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		command := rapid.OneOf(
			rapid.String(),
			rapid.SampledFrom([]string{"api", " api ", "API", "api api", "api;sh", "'api'", "", "sh -c api"}),
		).Draw(t, "command")
		terminal := rapid.Bool().Draw(t, "terminal")

		served := refusal(command, terminal) == ""

		want := !terminal && strings.TrimSpace(command) == "api"
		if served != want {
			t.Fatalf("refusal(%q, terminal %v) served = %v, want %v", command, terminal, served, want)
		}
	})
}
