package hosts

import (
	"errors"
	"regexp"
	"strings"
	"unicode"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/failure"
)

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidateRemote checks what reaching a host over SSH needs: a name of
// lowercase letters, digits and hyphens other than "local", an address ssh
// cannot mistake for an option, and a port from 1 to 65535. The name ends up
// in known_hosts and the address on ssh's command line, so neither may carry
// spaces or a leading hyphen.
func ValidateRemote(name, address string, port int) error {
	if !namePattern.MatchString(name) || name == LocalName {
		return failure.New(failure.InvalidArgument, "host name %q must be 1 to 63 lowercase letters, digits and hyphens, and not %q", name, LocalName).
			With("name", name)
	}
	if address == "" || strings.HasPrefix(address, "-") || strings.ContainsFunc(address, unicode.IsSpace) ||
		strings.ContainsFunc(address, unicode.IsControl) {
		return failure.New(failure.InvalidArgument, "address %q is not a host ssh can reach: it is empty, starts with a hyphen or holds spaces", address).
			With("address", address)
	}
	if port < 1 || port > 65535 {
		return failure.New(failure.InvalidArgument, "port %d is not between 1 and 65535", port).With("port", port)
	}
	return nil
}

func validateRecord(h Host) error {
	if err := ValidateRemote(h.Name, h.Address, h.Port); err != nil {
		return err
	}
	if _, err := parseHostKey(h.HostKey); err != nil {
		return failure.New(failure.InvalidArgument, "host key of %s is not one public key in authorized_keys format: %v", h.Name, err).
			With("name", h.Name)
	}
	return nil
}

func parseHostKey(hostKey string) (gossh.PublicKey, error) {
	key, _, _, rest, err := gossh.ParseAuthorizedKey([]byte(hostKey))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(rest)) != "" {
		return nil, errMoreThanOneKey
	}
	return key, nil
}

var errMoreThanOneKey = errors.New("more than one key")

// canonicalKey drops a valid key's comment and options.
func canonicalKey(hostKey string) string {
	key, _ := parseHostKey(hostKey)
	return strings.TrimSpace(string(gossh.MarshalAuthorizedKey(key)))
}
