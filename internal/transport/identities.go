package transport

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/hosts"
)

// offeredKeys is the fingerprints of the keys ssh offers the host: the
// agent's, unless IdentityAgent none or IdentitiesOnly rules them out, then
// the public halves of the identity files `ssh -G` resolves. It is best
// effort: a key it cannot read is left out, never guessed.
func offeredKeys(ctx context.Context, command []string, h hosts.Host) []string {
	args := append(slices.Clone(command[1:]), "-G", "-p", strconv.Itoa(h.Port), "-l", "hangar", h.Address)
	out, err := exec.CommandContext(ctx, command[0], args...).Output()
	fingerprints := []string{}
	if err != nil {
		return fingerprints
	}
	resolved := parseResolved(out)
	add := func(authorizedKey []byte) {
		key, _, _, _, err := gossh.ParseAuthorizedKey(authorizedKey)
		if err == nil && !slices.Contains(fingerprints, gossh.FingerprintSHA256(key)) {
			fingerprints = append(fingerprints, gossh.FingerprintSHA256(key))
		}
	}
	if resolved.agent != "none" && !resolved.identitiesOnly {
		for _, line := range agentKeys(ctx, resolved.agent) {
			add(line)
		}
	}
	for _, file := range resolved.identityFiles {
		if data, err := os.ReadFile(expandHome(file) + ".pub"); err == nil {
			add(data)
		}
	}
	return fingerprints
}

type resolvedConfig struct {
	identityFiles  []string
	identitiesOnly bool
	agent          string
}

// parseResolved reads the lowercase "keyword value" lines `ssh -G` prints.
func parseResolved(out []byte) resolvedConfig {
	var resolved resolvedConfig
	for line := range strings.Lines(string(out)) {
		keyword, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch keyword {
		case "identityfile":
			resolved.identityFiles = append(resolved.identityFiles, value)
		case "identitiesonly":
			resolved.identitiesOnly = value == "yes"
		case "identityagent":
			resolved.agent = value
		}
	}
	return resolved
}

// agentKeys lists the agent's keys with `ssh-add -L`, at the agent socket ssh
// would use; nothing when no agent answers.
func agentKeys(ctx context.Context, agent string) [][]byte {
	cmd := exec.CommandContext(ctx, "ssh-add", "-L")
	switch {
	case agent == "" || agent == "SSH_AUTH_SOCK":
	case strings.HasPrefix(agent, "$"):
		cmd.Env = append(os.Environ(), "SSH_AUTH_SOCK="+os.Getenv(agent[1:]))
	default:
		cmd.Env = append(os.Environ(), "SSH_AUTH_SOCK="+expandHome(agent))
	}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return bytes.Split(out, []byte("\n"))
}

// expandHome expands the ~/ and %d/ prefixes ssh's configuration allows.
func expandHome(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	for _, prefix := range []string{"~/", "%d/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			return home + "/" + rest
		}
	}
	return path
}
