package transport

import (
	"context"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/markmals/hangar/internal/hosts"
)

const (
	// idleTimeout ends an ssh process whose connection the client stopped
	// using, so a long-lived client does not keep sessions open for nothing.
	idleTimeout = 30 * time.Second
	// followUpTimeout bounds what classifying an ssh failure runs: `ssh -G`,
	// `ssh-add -L`, or a second connection to learn a changed host key.
	followUpTimeout = 15 * time.Second
)

// dialer starts one ssh process per HTTP connection to a recorded or probed
// host.
type dialer struct {
	host       hosts.Host
	command    []string
	knownHosts string
	// strict is StrictHostKeyChecking: "yes" for a recorded host,
	// "accept-new" to learn the key a host presents.
	strict string
}

func newDialer(h hosts.Host, ssh SSH, knownHosts, strict string) dialer {
	command := ssh.Command
	if len(command) == 0 {
		command = []string{"ssh"}
	}
	return dialer{host: h, command: command, knownHosts: knownHosts, strict: strict}
}

func (d dialer) httpClient() *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: d.dial, IdleConnTimeout: idleTimeout}}
}

func (d dialer) dial(context.Context, string, string) (net.Conn, error) {
	return startSSH(d.host.Name, d.argv(d.knownHosts, d.strict), d.classify)
}

func (d dialer) argv(knownHosts, strict string) []string {
	return append(slices.Clone(d.command),
		"-T",
		"-p", strconv.Itoa(d.host.Port),
		"-l", "hangar",
		"-o", "BatchMode=yes",
		// Quoted, because ssh splits the option's value into several files at spaces.
		"-o", `UserKnownHostsFile="`+knownHosts+`"`,
		"-o", "StrictHostKeyChecking="+strict,
		"-o", "HostKeyAlias="+hosts.KeyAlias(d.host.Name),
		"-o", "CheckHostIP=no",
		"-o", "HashKnownHosts=no",
		"-o", "ClearAllForwardings=yes",
		"-o", "ConnectTimeout=10",
		d.host.Address,
		"api",
	)
}
