// Package transport carries the service API from a command to a host: through
// the local Unix socket, or through the system ssh client to the service's
// SSH server, whose `api` command turns the session into one HTTP connection.
//
// Every failure is a *failure.Error:
//   - a host that does not answer is UNAVAILABLE (retryable), with details
//     "host" and "ssh" (ssh's own message);
//   - a key the host does not authorize is PRECONDITION_FAILED with details
//     reason "key-not-authorized", "host", and "keys" (the fingerprints of the
//     identities ssh offers), and a suggestion naming `hangar keys add` on the
//     host;
//   - a host key that no longer matches the recorded one is
//     PRECONDITION_FAILED with details reason "host-key-changed", "expected"
//     and "presented" fingerprints;
//   - an API version this build does not speak is PRECONDITION_FAILED with
//     details reason "api-version", "client" and "service" versions, and a
//     suggestion saying which side to upgrade;
//   - a failure the service reported passes through with its own code.
package transport

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/buildinfo"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
)

// baseURL is the URL every request goes to; the connection, not the host
// name, decides where it lands.
const baseURL = "http://hangar"

// SSH configures the ssh client hangar runs.
type SSH struct {
	// Command is the ssh program and any leading arguments; nil means
	// []string{"ssh"}. Tests pass ["ssh", "-F", "<config>"] to keep the
	// user's configuration out.
	Command []string
	// KnownHostsFile is hangar's own known-hosts file (hosts.Store), so a
	// service's host key never collides with the machine's OpenSSH host key.
	KnownHostsFile string
}

// Client returns an API client for the host, after checking that the
// service's API version equals this build's. A recorded host is reached with
// `ssh -p <port> -l hangar -o BatchMode=yes -o UserKnownHostsFile=<file>
// -o StrictHostKeyChecking=yes -o HostKeyAlias=hangar-<name> <address> api`,
// plus -T, CheckHostIP=no, HashKnownHosts=no and ClearAllForwardings=yes, so
// that nothing in ~/.ssh/config adds a terminal or a forward to the session,
// and ConnectTimeout=10, so a host that is down fails a read in seconds
// rather than when TCP gives up.
func Client(ctx context.Context, h hosts.Host, ssh SSH) (*api.ClientWithResponses, api.ServiceInfo, error) {
	var httpClient *http.Client
	switch h.Kind {
	case hosts.KindLocal:
		httpClient = localHTTPClient(h)
	case hosts.KindSSH:
		if err := hosts.ValidateRemote(h.Name, h.Address, h.Port); err != nil {
			return nil, api.ServiceInfo{}, err
		}
		if ssh.KnownHostsFile == "" {
			return nil, api.ServiceInfo{}, failure.New(failure.Internal, "no known-hosts file to check %s's host key against", h.Name)
		}
		httpClient = newDialer(h, ssh, ssh.KnownHostsFile, "yes").httpClient()
	default:
		return nil, api.ServiceInfo{}, failure.New(failure.Internal, "host %s has no kind hangar can reach", h.Name)
	}
	client, info, err := connect(ctx, h.Name, httpClient)
	if err != nil {
		httpClient.CloseIdleConnections()
	}
	return client, info, err
}

// Probe is what proving a connection to a new host learned.
type Probe struct {
	// HostKey is the key the service presented, in authorized_keys format.
	HostKey string
	Info    api.ServiceInfo
}

// ProbeHost connects to a host that is not recorded yet, records the host key
// it presents in a temporary known-hosts file, and fetches the service's
// info through the session. It checks the API version but not the host key;
// the caller compares Probe.HostKey with an expected fingerprint.
func ProbeHost(ctx context.Context, name, address string, port int, ssh SSH) (Probe, error) {
	if err := hosts.ValidateRemote(name, address, port); err != nil {
		return Probe{}, err
	}
	dir, err := os.MkdirTemp("", "hangar-probe-")
	if err != nil {
		return Probe{}, failure.New(failure.Internal, "create a temporary known-hosts file: %v", err)
	}
	defer os.RemoveAll(dir)
	knownHosts := filepath.Join(dir, "known_hosts")
	h := hosts.Host{Name: name, Kind: hosts.KindSSH, Address: address, Port: port}
	httpClient := newDialer(h, ssh, knownHosts, "accept-new").httpClient()
	defer httpClient.CloseIdleConnections()

	_, info, err := connect(ctx, name, httpClient)
	if err != nil {
		return Probe{}, err
	}
	hostKey, err := presentedKey(knownHosts, name)
	if err != nil {
		return Probe{}, err
	}
	return Probe{HostKey: hostKey, Info: info}, nil
}

func connect(ctx context.Context, host string, httpClient *http.Client) (*api.ClientWithResponses, api.ServiceInfo, error) {
	client, err := api.NewClientWithResponses(baseURL, api.WithHTTPClient(httpClient))
	if err != nil {
		return nil, api.ServiceInfo{}, failure.New(failure.Internal, "create the API client: %v", err)
	}
	resp, err := client.GetInfoWithResponse(ctx)
	if err != nil {
		return nil, api.ServiceInfo{}, CallFailure(host, err)
	}
	if resp.JSON200 == nil {
		return nil, api.ServiceInfo{}, ResponseFailure(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200.ApiVersion != buildinfo.APIVersion {
		return nil, api.ServiceInfo{}, versionMismatch(host, resp.JSON200.ApiVersion)
	}
	return client, *resp.JSON200, nil
}

func versionMismatch(host string, service int) *failure.Error {
	client := buildinfo.APIVersion
	failed := failure.New(failure.PreconditionFailed, "%s serves API version %d; this hangar speaks version %d", host, service, client).
		With("host", host).
		With("reason", "api-version").
		With("client", client).
		With("service", service)
	if service < client {
		return failed.Suggest(fmt.Sprintf("Upgrade hangar on %s to a release that serves API version %d", host, client))
	}
	return failed.Suggest(fmt.Sprintf("Upgrade hangar on this machine to a release that speaks API version %d", service))
}
