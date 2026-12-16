---
id: decision.0002
title: Remote Hosts Over Wish
status: accepted
established-by: proposal.0001
---

# Remote Hosts Over Wish

## Summary

The `hangar` command reaches another machine's service through an SSH server built into that service with Wish, which speaks hangar's API and nothing else, using keys hangar manages. The system SSH server is not involved.

## Context

Mark drives hangar from a Mac, and agents there need the same commands as on tangerine, against one or more hosts at once. The service on each host is the only holder of the GitHub App's key and the only writer of scale set state, so other machines must call its API rather than talk to GitHub themselves.

Reaching that API needs authentication, encryption and a path across both the LAN and the tailnet. Docker solves the same problem with `DOCKER_HOST=ssh://`, running a command through the system SSH server. On tangerine that would mean a shell account in the `hangar` group, and the `hangar` user is in `docker`, which is root on the host.

## Decision

Each service runs a Wish SSH server on `ssh.listen` (`:2222` by default). It accepts public-key authentication only, against keys in the service's state database, and exactly one command, `api`, whose session carries one HTTP connection to the same handler as the local socket. It refuses shells, terminals, other commands, subsystems and forwarding.

Keys are managed with `hangar keys add|list|remove`, which work only through the local socket on the host, so a key can never authorize another. The service records the key's name behind every change. A machine records a host with `hangar hosts add`, which proves the connection and pins the host key in `~/.config/hangar/known_hosts`, and then reaches it through the system `ssh` client, so `~/.ssh/config`, agents and identities work as they do for everything else.

## Rationale

A key authorized on a host reaches hangar and only hangar: there is no shell to escape into, so a stolen key cannot become root through Docker. Per-key names give every change an actor without a user account per caller. Using the system client on the calling side keeps the user's existing SSH setup, including 1Password's agent and `~/.ssh/config` aliases, and works over any network SSH works over. A separate known-hosts file keeps the service's host key from colliding with the machine's OpenSSH host key on port 22.

## Alternatives considered

- The system SSH server with a `dial-stdio` command, as Docker does — no port or keys for hangar to manage, but a caller needs a shell account in the `hangar` group, which is root-equivalent on tangerine; a Mac host needs Remote Login; the remote command depends on a non-interactive `PATH`, which Mise's shims do not join on macOS; and the service cannot tell which key made a change.
- An HTTPS port on the tailnet authorized by Tailscale identity — no keys, but it reaches only tailnet machines, not the LAN, and ties hangar to Tailscale's local API.
- An HTTPS port with client certificates — works anywhere, but needs a certificate authority and a way to issue and revoke certificates.
- Running the whole command over SSH (`ssh tangerine hangar …`) — nothing to build, but an agent sees one host at a time, discovery is a round trip away, and every argument passes through a remote shell's quoting.

## Consequences

### Good

- An authorized key can use hangar's API and nothing else on the host.
- Every change names the key behind it, in the state database, the journal and the receipt.
- The same command and the same contract work on the host and from any other machine, against several hosts at once.

### Bad

- Each host opens another port (2222) to the LAN and the tailnet.
- Hangar owns a second set of SSH keys and host keys, with their own authorization and revocation commands.
- Every authorized key may change enrollment; keys limited to reading are future work.
