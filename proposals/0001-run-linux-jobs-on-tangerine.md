---
id: proposal.0001
title: Run Linux Jobs on Tangerine
authors: [markmals]
status: draft
pull-request: https://github.com/markmals/hangar/pull/1
issues: []
supersedes: []
---

# Run Linux Jobs on Tangerine

## Summary

Hangar's first version: a service on tangerine that runs enrolled private repositories' Linux jobs in single-use Docker containers through GitHub's runner scale sets, and an agent-first `hangar` command, on tangerine or on a Mac across the LAN or tailnet, to enroll repositories and see what is running.

## Motivation

Mark's personal account is on GitHub Free. Its private repositories get 2,000 included Actions minutes a month, worth about $12 of Linux time, and a $10 spending limit covers the rest. The limit has been reached three months running: $10.00 in October, $8.10 in November, and $10.00 by December 16. Once it is reached, GitHub refuses every hosted job on a private repository, Linux included. Since December 5 that has meant 670 refused jobs in magic-passport, field-guide and theme-parks, whose CI has never run, and 14 magic-passport pull requests merged without it. Workbench, the process these repositories follow, marks a pull request ready and merges it only after CI passes, so a refused CI blocks the process itself, not just the bill.

Most of the money is macOS minutes, which cost about ten times Linux. An M5 Pro Mac mini arriving in January will take those in a later change. The Linux jobs are cheap but still eat the included minutes and stop with everything else at the limit. Tangerine, an always-on i9-12900K on Mark's tailnet, can run them today for nothing.

GitHub offers personal accounts no account-wide self-hosted runners: a runner registers to one repository. Registering, updating and cleaning up a runner for each of Mark's 33 private repositories by hand does not happen. Today no repository has a self-hosted runner, and the workaround is waiting for the next billing month.

## Domain grounding

### Established context

- **Billing.** Self-hosted runner minutes are free. GitHub announced a $0.002-per-minute charge for them on private repositories in December 2025 and postponed it within two days "to re-evaluate our approach"; no new date has been announced ([changelog](https://github.blog/changelog/2025-12-16-coming-soon-simpler-pricing-and-a-better-experience-for-github-actions/), [The Register](https://www.theregister.com/2025/12/17/github_charge_dev_own_hardware/)). Hosted Linux minutes cost $0.006, Windows $0.010 and macOS $0.062.
- **Registration scopes.** Self-hosted runners register to a repository, an organization or an enterprise. A personal account has only the repository scope. An organization groups its runners in runner groups; the default group does not serve public repositories unless an owner allows it.
- **Runner scale sets** ([actions/scaleset](https://github.com/actions/scaleset), public preview since February 2026, the client Actions Runner Controller itself has used since 0.14). A scale set is registered to one scope; its name is the label workflows target with `runs-on`. Its owner holds a long-poll message session and reports the most runners it can start (`maxCapacity`). GitHub matches jobs to the scale set and reports `statistics.TotalAssignedJobs`; the owner acquires available jobs, generates a just-in-time (JIT) runner configuration for each runner it starts, and acknowledges each message. A JIT runner runs one job and is then removed by GitHub. Unacknowledged messages are redelivered. A job assigned but not picked up in time is reassigned, up to three times.
- **Authentication.** A GitHub App is GitHub's recommended credential for scale sets: repository-scope registration needs the repository permission Administration (read and write) and Metadata (read) ([GitHub Docs](https://docs.github.com/en/actions/tutorials/use-actions-runner-controller/authenticate-to-the-api)). Writing a repository's Actions variables needs the repository permission Variables (read and write); reading workflow files needs Contents (read).
- **Runner image.** `ghcr.io/actions/actions-runner` is GitHub's minimal runner image: the runner and little else. GitHub's hosted `ubuntu-latest` image carries hundreds of preinstalled tools.
- **Security.** GitHub recommends against self-hosted runners on public repositories, where a pull request from a fork can run code on the runner's machine ([Security hardening](https://docs.github.com/en/actions/security-for-github-actions/security-guides/security-hardening-for-github-actions#hardening-for-self-hosted-runners)).
- **Reaching a local API over SSH.** Docker's command reaches a remote engine with `DOCKER_HOST=ssh://user@host`: it runs `docker system dial-stdio` on the remote machine through the system `ssh` client and speaks the engine's HTTP API over that connection, so SSH supplies authentication and encryption and the engine opens no port ([Docker docs](https://docs.docker.com/engine/security/protect-access/#use-ssh-to-protect-the-docker-daemon-socket)).

### Repository observations

- Tangerine runs Ubuntu 26.04.1 with 16 cores (24 threads), 14 GiB of memory and 4 GiB of swap, 136 GB free disk, Docker 28.4 and `/dev/kvm`. It also hosts Plex, Transmission, troved, Samba, cloudflared and Tailscale, and it reaches the network over Wi-Fi only.
- Of Mark's 122 active repositories, 33 are private; only 2 of those are Rust (ref, mela2sql). None of the private repositories' workflows uses `services:`, `container:` or Docker. Their Linux jobs install their tools with `jdx/mise-action`.
- Since 2026-12-16, nine private repositories' CI workflows pick their runner from the repository variables `LINUX_RUNNER` and `MACOS_RUNNER`, defaulting to GitHub's labels: OpenEmu (`build-check.yml`), ref (ref#2), mela2sql (mela2sql#3), trove (trove#114), Boxie (Boxie#5), gourmand (gourmand#3), magic-passport (magic-passport#43), field-guide (field-guide#4) and theme-parks (theme-parks#1). Every other workflow still names `ubuntu-latest` directly.
- Mark's release workflows deliberately restore no cache, so a lower-trust workflow cannot poison what a release builds.

### Relevant constraints and principles

- The vision's principles: private repositories only; the hosted runner stays the fallback; GitHub schedules and hangar provisions; agent-first; clean runners before warm caches.
- Tangerine is a shared household host: jobs must not starve Plex or the other services, and must not reach the home network or the tailnet.
- The `designing-agent-first-clis` skill is the contract for every command.

### Quality bar

- A Linux job from the nine repositories passes on tangerine as it does on `ubuntu-latest`.
- No job can read anything another job left behind, and no job can reach the LAN, the tailnet or tangerine's own services.
- With two jobs running, tangerine's other services stay responsive.
- An agent given only `hangar --help` enrolls a repository, verifies it, and takes it back out.

### Remaining uncertainty

- Several scale sets share one machine's capacity. How GitHub treats jobs assigned to a scale set beyond what it acquires, after the third reassignment, is not documented; the design avoids it by never reporting more capacity than is free, and implementation tests contention directly.
- `actions/scaleset` is a public preview whose interfaces may change; hangar pins a release.
- How quickly GitHub stops accepting an outdated runner version from a JIT runner is not documented; the design keeps the image current instead of finding out.

## Existing baseline

No repository has a self-hosted runner, and Mark has no runner tooling. The closest prior art is [`examples/dockerscaleset`](https://github.com/actions/scaleset/tree/main/examples/dockerscaleset) in the scale set client's repository: one scale set per process, one Docker container per JIT runner.

Worth keeping: acquire available jobs before anything else, scale from `TotalAssignedJobs` rather than counting messages, remove a runner's container on its `JobCompleted` message, and treat redelivered messages as no-ops.

Incidental or wrong for hangar: it deletes the scale set on exit, stranding queued jobs; it acquires every available job whatever its capacity; it serves one scope per process; its containers run on Docker's default bridge with no memory, CPU or process limits; and it runs the floating `latest` image.

## Proposed solution

One Go binary, `hangar`, is both the service and the command. On tangerine, `hangar service run` runs under systemd as the `hangar` user. It holds one scale set session per enrolled repository, shares tangerine's job slots among them, and starts one container per acquired job from a runner image hangar builds. The containers run on a network that reaches the internet and nothing else. The service is the only thing that talks to GitHub's scale set service, and the only holder of the GitHub App's private key. Every other `hangar` command is a thin client of the service's API, which listens on a Unix socket that only the `hangar` group can open.

The same command works from Mark's Mac. `hangar hosts add tangerine` records a host by its SSH destination, and from then on `--host tangerine` carries each request over SSH to that host's socket, the way `docker` reaches a remote engine through `ssh://`. Any machine SSH reaches works, over the LAN or the tailnet, with the keys and `~/.ssh/config` the Mac already uses; the service opens no network port of its own. A Mac mini running its own hangar service later becomes one more host.

Enrolling a repository creates its `tangerine` scale set and sets its `LINUX_RUNNER` variable to `tangerine`. Every workflow job that reads the variable then runs on tangerine; taking the repository out removes the variable first, so new runs go back to GitHub's runners, then removes the scale set once nothing is assigned to it.

```text
hangar hosts add tangerine --ssh tangerine                      → host recorded; reachable, service 0.1.0, pool "tangerine" (2 slots)
hangar repos enable markmals/ref --host tangerine --dry-run     → plan: create scale set "tangerine", set LINUX_RUNNER=tangerine; ci.yml reads it
hangar repos enable markmals/ref --host tangerine               → receipt: enabled, scale set 41, variable set
push to a pull request on markmals/ref                          → the Check job runs in a fresh container on tangerine
hangar jobs list                                                → tangerine: markmals/ref · CI / Check · running · 2m
hangar repos enable markmals/remix-meetup-2025-02 --host tangerine → PRECONDITION_FAILED: public repository; nothing changed
```

## Detailed design

The project has no current specifications yet. This change creates them; each item says where it lives.

### Stack

Go 1.26 (the version trove pins), built with `CGO_ENABLED=0` into one static executable for `linux-amd64` and `darwin-arm64`. Cobra parses arguments under Fang, with Fang's styling only on help and `--output text`. `net/http` serves and calls the service's API, which `openapi.yaml` describes and `oapi-codegen` turns into both the server and the client; oasdiff fails CI on any change to the document that could break an older client, because a Mac's command and a host's service upgrade separately. `encoding/json` serializes, `log/slog` logs JSON lines to the journal, `embed` carries the shipped Markdown, and `database/sql` with `glebarez/go-sqlite` (pure Go) keeps the service's state. `github.com/actions/scaleset` and its `listener` package talk to the scale set service; the Docker Engine API starts containers; the system `ssh` client carries remote requests. Tests use `testing` and `go test`, with snapshot files in `testdata/`; `go fmt` and `go vet` are the format and lint gate, added to `hk.pkl` and run by `mise run check`. This choice is recorded in a new decision, `decisions/go-and-the-scale-set-client.md`.

### Command contract

`internal/registry` declares every command once: arguments, defaults, bounds, effects, requirements, dry-run and idempotency semantics, errors, examples, and the result schema. The Cobra command tree, help, `schema`, `cli search` and the generated reference `docs/cli.md` all come from it, and drift tests fail when they disagree. Results are JSON on stdout whatever the terminal; errors are one JSON object on stderr, `{"error": {code, message, retryable, details, suggestions}}`, with exit statuses 2 (invalid argument), 3 (not found or precondition failed), 4 (conflict), 5 (unavailable, retryable) and 70 (internal). Collections page with `items`, `hasMore` and `nextCursor`. Nothing prompts. A command that changes anything takes `--dry-run`, which resolves the target and validates every precondition, including GitHub's current state, and changes nothing anywhere.

| Command                                                                                          | Does                                                                                                                                                                                                                                                                                                                                      |
| ------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `hangar --help`, `--version`, `cli search`, `schema`, `docs search`, `docs show`, `context show` | Discovery, local and credential-free, except that `context show` contacts each host to say whether it answers. It reports the known hosts (the local socket, if one exists, and each recorded host), which one a command would use, and for each whether its service answers, its version, and its pool (label, variable, slots, limits). |
| `hosts add <name> --ssh <destination> [--remote-command <command>] [--dry-run]`                  | Records a host on this machine, after proving the connection: SSH reaches it without prompting, the remote command reaches a service, and the API versions are compatible. `--remote-command` defaults to `hangar service dial-stdio`.                                                                                                    |
| `hosts list`, `hosts get <name>`, `hosts remove <name> [--dry-run]`                              | The recorded hosts, with reachability, service version and pool; removing a host forgets it here and changes nothing on it.                                                                                                                                                                                                               |
| `service dial-stdio`                                                                             | Connects its standard input and output to the local service's socket. A remote command runs it; nothing else needs it.                                                                                                                                                                                                                    |
| `repos list [--enrolled] [--limit] [--cursor]`                                                   | Every repository the GitHub App can see: owner, visibility, archived, enrolled, and whether its workflows read the pool's variable (`reads-variable`, `hardcoded`, `none`), with the workflow files involved.                                                                                                                             |
| `repos get <owner/repo>`                                                                         | One repository as above, plus its scale set ID, assigned and running job counts, and enrollment state: `enabled`, `draining`, or `not-enrolled`.                                                                                                                                                                                          |
| `repos enable <owner/repo> [--dry-run]`                                                          | Enrolls: creates the scale set, opens its session, sets the variable. Receipt: target, scale set, variable, outcome `enabled` or `already-enabled`, and a caveat when no workflow reads the variable yet.                                                                                                                                 |
| `repos disable <owner/repo> [--wait] [--timeout] [--dry-run]`                                    | Removes the variable, then deletes the scale set once nothing is assigned to it. Outcome `disabled` or `draining`; `--wait` blocks until `disabled` and exits 5 on timeout with the last known state.                                                                                                                                     |
| `jobs list [--limit] [--cursor]`                                                                 | Running jobs and the most recent finished ones: repository, workflow and job name, runner, container, start, duration, result.                                                                                                                                                                                                            |
| `service status`                                                                                 | Whether each session is connected or backing off, slots in use, the runner image and its runner version, and the last errors.                                                                                                                                                                                                             |
| `service run`                                                                                    | The service in the foreground; systemd runs it.                                                                                                                                                                                                                                                                                           |
| `host check`                                                                                     | Read-only checks of the host: Docker access, the runner network, the firewall (proven by a probe container, see Isolation), the App credential, the image, and the service. Each check passes, warns or fails, with the repair.                                                                                                           |
| `image build [--dry-run]`, `image get`                                                           | Builds the runner image for the current actions/runner release, or reports the image in use.                                                                                                                                                                                                                                              |

### Hosts and the connection to them

- **Hosts.** A host is a machine running a hangar service. This machine's hosts are its local socket, `/run/hangar/hangar.sock` on Linux and `/var/run/hangar/hangar.sock` on macOS, when it exists, named `local`, and the hosts recorded in `~/.config/hangar/hosts.toml` by `hosts add`. A recorded host is a name, an SSH destination (anything `ssh` accepts: an alias from `~/.ssh/config`, `user@name.local` on the LAN, a MagicDNS name or tailnet address), and a remote command.
- **Connection.** A command for a recorded host runs `ssh -o BatchMode=yes <destination> <remote command>` and speaks the same HTTP API over that connection's standard input and output that it speaks to a local socket. SSH does authentication, host-key verification and encryption; `BatchMode` makes an unanswerable prompt a failure instead of a hang. Authorization is the remote user's membership in the host's `hangar` group, exactly as for a local user. The service never listens on a network port.
- **Choosing a host.** `--host <name>`, else `HANGAR_HOST`, else the only known host. A command that changes anything fails with `INVALID_ARGUMENT`, listing the hosts, when more than one is known and none is named; hangar never picks one silently. Reads (`repos list`, `repos get`, `jobs list`, `service status`) without a host ask every known host and label each item with its host; a host that does not answer appears in the result's `unreachable` list with its error, and the command still exits 0 with the rest, marked partial.
- **Where commands run.** Discovery runs locally. Every other command except `service run`, `service dial-stdio` and `hosts *` goes to a host's service, so `host check` and `image build` on a remote host run there and report from there.
- **Failures.** SSH unable to reach the host is `UNAVAILABLE` (exit 5, retryable), with the host and SSH's own message. SSH refusing the key, or a host key that does not match, is `PRECONDITION_FAILED` (exit 3) with the command to try by hand, `ssh -o BatchMode=yes <destination> true`. A remote user outside the `hangar` group, or a remote command that is not found, is `PRECONDITION_FAILED` saying which. An API version the command does not support is `PRECONDITION_FAILED` naming both versions and which side to upgrade.

Enrollment rules:

- A repository that is public, archived, or not visible to the App is refused with `PRECONDITION_FAILED` (or `NOT_FOUND`) and nothing changes. The details say which.
- A `LINUX_RUNNER` variable already set to another value is a `CONFLICT`; hangar never overwrites a value it did not set.
- A scale set named `tangerine` that exists without hangar's record of it is adopted, because only hangar creates them, and reported as `already-enabled`.
- Repeating an enable or disable reports the current state and changes nothing.

### The service

- **State.** `/var/lib/hangar/hangar.sqlite3` holds enrolled repositories, their scale set IDs and enrollment state, and job history. The service is its only writer.
- **Configuration.** `/etc/hangar/config.toml` names the GitHub App and the one pool: label `tangerine`, variable `LINUX_RUNNER`, job slots, per-job memory, CPUs and process limits, the job time limit (6 hours, GitHub's hosted limit), the image, and the network. Defaults for the limits are an open question below.
- **Sessions.** One session per enrolled repository, reopened with backoff when it drops; a scale set's session conflict (another process holds it) is reported in `service status`, never fought over.
- **Capacity.** Slots are shared across all sessions. Each poll reports the free slots as `maxCapacity`; hangar acquires at most as many jobs as it has free slots, reserving a slot at acquisition and releasing it when the runner's container exits.
- **Privacy re-check.** Before starting a runner, hangar confirms the repository is still private, from an answer at most 60 seconds old. A repository found public is disabled at once, its assigned jobs get no runner, and the event is logged and shown in `service status`.
- **Runners.** Each acquired job gets one container: the hangar image, user `runner`, the JIT configuration in its environment, the runner network, the configured memory, CPU and process limits, no Docker socket, no host mounts, and labels naming the pool and repository. The container is removed when its runner exits, on the job's `JobCompleted` message, or at the job time limit. At startup the service removes any hangar-labeled container left from before.
- **Shutdown.** Stopping the service stops acquiring, lets running jobs finish until systemd's stop timeout, then removes their containers. Scale sets are never deleted at shutdown, so queued jobs wait for the service to come back rather than being stranded.
- **Image.** `deploy/runner/Dockerfile` builds on `ghcr.io/actions/actions-runner` at a pinned runner version and adds what the nine repositories' Linux jobs need beyond `mise-action`: `build-essential`, `pkg-config`, `libssl-dev`, `git`, `curl`, `unzip`, `zstd`, `jq`, `python3`, and passwordless `sudo` inside the container, as GitHub's images have. The service checks for a new actions/runner release daily and builds a new image; new jobs use it, running jobs finish on the old one.

### Isolation

The runner network is a Docker bridge network, `hangar-runners`. nftables rules installed with the service let it reach the internet and drop everything bound for 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10 (the tailnet), 169.254.0.0/16, fc00::/7, fe80::/10, and tangerine itself, except DNS through Docker's resolver. `host check` proves the rules with a probe container on that network, which must reach `https://api.github.com` and must fail to reach the LAN gateway, tangerine's Samba port, and a tailnet address.

Nothing outlives a job: no volume, cache or workspace is shared between containers. Jobs reach GitHub's cache service over the network as they do on hosted runners.

### GitHub App and credentials

A GitHub App named `hangar`, owned by Mark, with repository permissions Administration (read and write), Variables (read and write), Contents (read) and Metadata (read), installed on the `markmals` account for all repositories. Mark creates it from a manifest in `deploy/github-app.json` and installs it in the browser; hangar never creates or installs it. The private key is stored in 1Password's Agentic Automation vault and placed on tangerine as a systemd credential readable only by the service. No key, installation token or JIT configuration appears in an argument, a log line, the state database or a result.

### Packaging, install and release

- **Package.** A `.deb` built with nfpm carries `/usr/bin/hangar`, the systemd unit, a sysusers entry creating the `hangar` user and group (with the `hangar` user in `docker`), the nftables rules, and `/etc/hangar/config.toml` as a conffile. Installing it on tangerine with `apt install ./hangar_<version>_amd64.deb` is the whole install; Mark's `orion` user joins the `hangar` group so agents can use the socket, locally or over SSH.
- **Release.** Knope owns versions, the changelog and releases from change files, as in Mark's other projects. A release attaches the `.deb` and `linux-amd64` and `darwin-arm64` archives. `knope.toml`, `prepare-release.yml` and `release.yml` are added.
- **The command on a Mac.** `mise use -g github:markmals/hangar` installs the `darwin-arm64` archive; Mise reads the private repository's releases with Mark's GitHub token. A Homebrew formula waits until the repository is public: Mark's tap is public and could not download a private repository's archives.
- **Deploy.** `mise run deploy` installs a built `.deb` on tangerine over SSH and restarts the service.

### Records and documents

- `AGENTS.md`: purpose and layout, commands, platform rules, and how to exercise a change (the preview below).
- `guides/enrolling-a-repository.md`: what enrollment does, how a workflow reads the variable, how to verify a job ran on tangerine, and how to take a repository out.
- `guides/setting-up-a-host.md`: creating and installing the App, installing the package, `host check`.
- `docs/cli.md`: generated from the registry.
- `policies/private-repositories-only.md`: hangar never enrolls or serves a public repository, and re-checks before every runner.
- `decisions/go-and-the-scale-set-client.md`: Go and `actions/scaleset`, and why.

## Compatibility

No existing users or data. For repositories, enrollment is opt-in and reversible: their workflows keep GitHub's label as the variable's default, so an unenrolled repository or a stopped service sends jobs back to GitHub-hosted runners. A job already queued for `tangerine` when the service stops waits for it to return, up to GitHub's 24-hour queue limit.

## Implications on adoption

- Mark creates and installs the GitHub App once, in the browser, and stores its key in 1Password.
- Tangerine needs root once, to install the package; afterwards hangar runs unprivileged except for its Docker access, which is root-equivalent on the host.
- A machine that drives remote hosts needs the `hangar` command (Mise) and SSH access that works without prompting: an agent uses a key loaded for it, because a 1Password Touch ID approval cannot be answered unattended. The remote user is added to the host's `hangar` group. A Mac becoming a host later turns on Remote Login.
- A repository's jobs move only where its workflows read `LINUX_RUNNER`; for other repositories `repos list` shows which workflow files still name `ubuntu-latest`.
- Fully reversible: disable each repository, remove the package, delete the App.

## Scope

- The `hangar` binary: the command contract, discovery, the commands above, the service, the API in `openapi.yaml`, and the SSH connection to recorded hosts.
- The runner image, the nftables rules, the systemd unit, the `.deb`, the App manifest.
- Install on tangerine, and enrollment of the nine repositories whose `ci.yml` reads `LINUX_RUNNER`.
- Tests: the registry drift tests, the command contract against a fake GitHub and a fake Docker, capacity under contention across three scale sets, the privacy re-check, drain on disable, the remote connection against a fake `ssh` (unreachable, refused key, missing group, missing command, version mismatch, one of two hosts down during a read), and snapshot tests of help, schemas and the reference.
- The release flow and the records and documents listed above.

### Out of scope

- **Organizations and automatic enrollment of new repositories.** Organization-level scale sets, organization variables, and enrolling each new private repository as it appears belong to the next proposal, so this one stays one coherent change. Mark's organizations have five private repositories, all with almost no CI.
- **Rewriting other repositories' workflows** to read `LINUX_RUNNER`: `repos list` reports them; changing them is per-repository work.
- **macOS jobs and the Mac mini, persistent build caches, release jobs on owned machines, Linux arm64**: beyond the minimum in the vision.
- **Finding hosts automatically** on the LAN or the tailnet: hosts are recorded by name, which is enough for two machines.
- **A Homebrew formula**: needs a public repository; Mise installs the command meanwhile.

## Preview

- Artifact: the pull request's `.deb`, installed on tangerine as a second instance, `hangar-preview`, with its own pool label `tangerine-preview`, one job slot, its own socket and state, and the pull request's `darwin-arm64` build on Mark's Mac. On the Mac, Mark records the preview as a host (`hangar hosts add tangerine-preview --ssh tangerine --remote-command "hangar-preview service dial-stdio"`), enrolls a private scratch repository, `markmals/hangar-sandbox`, pushes to it, and watches the job run on tangerine with `jobs list`. The sandbox's workflow prints the runner name, checks that the LAN and tailnet are unreachable, and builds a small Rust crate. Cleanup removes the preview instance, its scale set and the recorded host; deleting the sandbox repository waits for Mark's say-so.
- Reason: hangar is a service whose behavior only shows with GitHub assigning real jobs to a real host, driven from another machine; installable executables on the host and on the Mac that drives it are the cheapest realistic exercise, and a separate label keeps the preview from taking production jobs.

## Policies and decisions checked

- `policies/` and `decisions/` are empty. This proposal adds `policies/private-repositories-only.md` and `decisions/go-and-the-scale-set-client.md`; approving the proposal agrees them.
- The vision's design principles: each is carried by the design above (privacy refusal and re-check; the variable with GitHub's default; scale sets with no inbound ports; the command contract; no shared state between jobs).

## Future directions

- Organizations and automatic enrollment of new private repositories, the next proposal.
- Finding hangar hosts automatically: a service advertising itself over Bonjour on the LAN, or Tailscale tags marking hosts on the tailnet.
- A pool on the Mac mini for macOS jobs, one virtual machine per job, with the `MACOS_RUNNER` variable the nine repositories already read.
- Per-repository build caches for CI jobs, never offered to release workflows.
- Opening pull requests that move a repository's workflows onto the variable.
- Templates in Mark's agentic-projects repository naming runners through the variables, so new repositories are ready from their first commit.

## Alternatives considered

- **One persistent runner per repository** (`config.sh`, one process each) — dozens of idle processes, no shared limit on concurrent jobs, and state left between jobs unless each is ephemeral and re-registered.
- **Webhook-driven JIT runners** through a GitHub App's `workflow_job` events — needs a public endpoint (through cloudflared) and a reconciler for missed deliveries; scale sets need neither.
- **GARM with Incus** — mature and supports repository-level scale sets, but adds a server, a database and Incus to tangerine, and its CLI is not built for agents. The fallback if the scale set client disappoints.
- **Actions Runner Controller on k3s** — a cluster for one machine.
- **Rust with a hand-written scale set client** — consistent with Mark's other CLIs, but the protocol is a preview documented only by the Go client. Mark chose Go.
- **The CLI on every machine, talking to GitHub directly** — two writers of scale set state and the App key on every machine; the service as single writer keeps the key on tangerine.
- **An SSH server inside the service, built with Wish** — no system `sshd` needed on a host and keys that reach only hangar, not a shell. It costs a new listening port on the household LAN, host-key and authorized-key management in hangar, and an SSH client in the command that would have to reimplement the aliases, agents and jump hosts `~/.ssh/config` already gives the system client. Worth revisiting if a host should grant hangar access without a shell account.
- **An HTTPS port on the tailnet, authorized by Tailscale identity** — no keys to manage, but it reaches only tailnet machines, not the LAN, and ties hangar to Tailscale's local API.
- **An HTTPS port with client certificates** — works anywhere, but adds a certificate authority, issuing and revoking client certificates, and a port open on the LAN.
- **Running the whole command over SSH** (`ssh tangerine hangar …`, this proposal's first draft) — nothing to build, but an agent sees one host at a time with no combined view, the Mac needs no `hangar` of its own so `schema` and `cli search` are a round trip away, and every argument passes through a remote shell's quoting.
- **A virtual machine per job** — stronger isolation and Docker inside jobs, at the cost of an image pipeline and boot time. Containers on an isolated network suffice for one owner's private repositories whose workflows use no Docker; virtual machines arrive with macOS anyway.
- **Moving private repositories into an organization** for one organization-level runner — changes URLs and billing for every repository, when enrollment per repository is now one command.

## Open questions

- [NEEDS CLARIFICATION: How much of tangerine may CI take? Proposed: 2 jobs at once, each limited to 6 GiB of memory, 10 CPUs and 4,096 processes, leaving about 2 GiB and 4 threads for Plex, Transmission and the rest. Linking Rust is the memory-hungry step.]
