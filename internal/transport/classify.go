package transport

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
)

// classify says why an ssh process exited with a non-zero status, from what
// it wrote to stderr.
func (d dialer) classify(status int, stderr string) error {
	ctx, cancel := context.WithTimeout(context.Background(), followUpTimeout)
	defer cancel()
	switch {
	case strings.Contains(stderr, "Permission denied (publickey"):
		return d.keyNotAuthorized(ctx)
	case strings.Contains(stderr, "Host key verification failed") && d.host.HostKey != "":
		return d.hostKeyChanged(ctx)
	}
	return d.unavailable(status, stderr)
}

func (d dialer) unavailable(status int, stderr string) *failure.Error {
	message := sshMessage(stderr)
	if message == "" {
		message = fmt.Sprintf("ssh exited with status %d", status)
	}
	return failure.New(failure.Unavailable, "%s did not answer", d.host.Name).
		With("host", d.host.Name).
		With("ssh", message)
}

// sshMessage is ssh's diagnostics on one line, without the notes it prints on
// every connection.
func sshMessage(stderr string) string {
	var lines []string
	for line := range strings.Lines(stderr) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Warning: Permanently added") ||
			strings.HasPrefix(line, "Pseudo-terminal will not be allocated") {
			continue
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "; ")
}

func (d dialer) keyNotAuthorized(ctx context.Context) *failure.Error {
	name := d.host.Name
	return failure.New(failure.PreconditionFailed, "%s refused this machine's key", name).
		With("host", name).
		With("reason", "key-not-authorized").
		With("keys", offeredKeys(ctx, d.command, d.host)).
		Suggest(fmt.Sprintf("On %s: hangar keys add <name> --public-key - < key.pub", name))
}

func (d dialer) hostKeyChanged(ctx context.Context) error {
	presentedKey, err := d.learnHostKey(ctx)
	if err != nil {
		return err
	}
	name, expected, presented := d.host.Name, d.host.Fingerprint(), fingerprint(presentedKey)
	readd := fmt.Sprintf("hangar hosts remove %s && hangar hosts add %s --address %s --port %d --fingerprint %s",
		name, name, d.host.Address, d.host.Port, presented)
	if presented == expected {
		return failure.New(failure.PreconditionFailed, "%s does not hold %s's recorded host key", d.knownHosts, name).
			With("host", name).
			With("reason", "known-hosts-out-of-date").
			With("file", d.knownHosts).
			Suggest(readd)
	}
	return failure.New(failure.PreconditionFailed, "%s presented a host key other than the one recorded", name).
		With("host", name).
		With("reason", "host-key-changed").
		With("expected", expected).
		With("presented", presented).
		Suggest(
			fmt.Sprintf("Compare %s with the fingerprint `hangar context show` reports on %s; if they differ, another machine answers at %s", presented, name, d.host.Address),
			"If the host's key changed on purpose: "+readd,
		)
}

// learnHostKey connects once more, accepting whatever host key is presented
// into a throwaway known-hosts file, to say which key the host presents now.
func (d dialer) learnHostKey(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "hangar-probe-")
	if err != nil {
		return "", failure.New(failure.Internal, "create a temporary known-hosts file: %v", err)
	}
	defer os.RemoveAll(dir)
	knownHosts := filepath.Join(dir, "known_hosts")
	argv := d.argv(knownHosts, "accept-new")
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	// Whether the session then succeeds does not matter: ssh records the key
	// before it authenticates.
	cmd.Run()
	key, err := presentedKey(knownHosts, d.host.Name)
	if err != nil {
		return "", d.unavailable(cmd.ProcessState.ExitCode(), stderr.String())
	}
	return key, nil
}

// presentedKey reads the key ssh recorded for the host in a known-hosts file
// it wrote with HashKnownHosts=no.
func presentedKey(knownHosts, name string) (string, error) {
	data, err := os.ReadFile(knownHosts)
	if err != nil {
		return "", failure.New(failure.Internal, "ssh recorded no host key for %s: %v", name, err)
	}
	for line := range strings.Lines(string(data)) {
		if fields := strings.Fields(line); len(fields) >= 3 && fields[0] == hosts.KeyAlias(name) {
			return fields[1] + " " + fields[2], nil
		}
	}
	return "", failure.New(failure.Internal, "ssh recorded no host key for %s", name)
}

func fingerprint(authorizedKey string) string {
	key, _, _, _, err := gossh.ParseAuthorizedKey([]byte(authorizedKey))
	if err != nil {
		return ""
	}
	return gossh.FingerprintSHA256(key)
}
