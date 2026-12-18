---
id: proposal.0002
title: Run macOS Jobs on Firebird
authors: [markmals]
status: draft
pull-request: https://github.com/markmals/hangar/pull/8
issues: []
supersedes: []
---

# Run macOS Jobs on Firebird

## Summary

Add a macOS virtual-machine runner engine to hangar so Firebird, Mark's M5 Pro Mac mini, runs enrolled private repositories' `MACOS_RUNNER` jobs in ephemeral Apple Silicon VMs, isolated by `pf`, built from cached public OCI Xcode base images, and distributed via GitHub releases and Mark's Homebrew tap.

## Motivation

Tangerine already runs the Linux jobs of Mark's enrolled private repositories, but macOS minutes are where the Actions spending limit actually burns: GitHub bills hosted macOS minutes at roughly ten times the Linux rate ($0.062/min vs $0.006/min). Once the monthly spending limit is hit, GitHub refuses every hosted job on private repositories — blocking Workbench's CI gate on macOS and iOS projects alike.

Nine private repositories already read `MACOS_RUNNER` in their CI workflows with `macos-latest` as the fallback, waiting for a macOS host. An M5 Pro Mac mini (`firebird`, 64 GB unified memory, 18-core CPU, 1 TB SSD, 10GbE) is arriving in days as an always-on headless build machine for autonomous coding agents. Because tangerine is x64 Linux and cannot run macOS guests, today all private macOS CI still falls back to billed GitHub-hosted runners.

## Domain grounding

### Established context

- **Apple Silicon macOS virtualization and the 2-VM cap.** On Apple Silicon, macOS guests run through Apple's `Virtualization.framework` (`VZVirtualMachine`, `VZMacPlatformConfiguration`, `VZMacOSBootLoader`). Both Apple's macOS Software License Agreement (§2.B.iii) and the host XNU kernel (`hv_apple_isa_vm_quota`) hard-cap concurrent active macOS guests at **2** per physical Mac; starting a third fails with `VZErrorDomain Code=6` (`VZError.Code.virtualMachineLimitExceeded`). Linux guests do not count toward this cap.
- **Code signing and entitlements.** Any executable that instantiates `VZVirtualMachine` must be signed (ad-hoc `codesign --sign -` suffices locally) with the `com.apple.security.virtualization` boolean entitlement; unsigned binaries fail immediately at runtime ([Apple Virtualization docs](https://developer.apple.com/documentation/virtualization)).
- **APFS copy-on-write cloning.** `clonefile(2)` on APFS creates instant, zero-copy clones of multi-gigabyte VM disk images (`disk.img`) and auxiliary storage (`nvram.bin`), consuming physical blocks only for guest writes. Deleting a clone after a job reclaims those blocks immediately.
- **Headless macOS guests, Xcode, and iOS Simulator.** A macOS guest requires a `VZMacGraphicsDeviceConfiguration` (paravirtualized Metal-backed display) to boot, even when no host window (`VZVirtualMachineView`) is attached. Full Xcode builds, CoreSimulator / iOS Simulator tests, Keychain operations, and Playwright/Chromium inside the guest require an active logged-in GUI session (`Aqua` / `WindowServer`) _inside_ the guest (standard in CI base images via auto-login), not on the host.
- **Host-to-guest control over `virtio-vsock`.** `VZVirtioSocketDeviceConfiguration` exposes a hypervisor-level point-to-point socket between host and guest with zero TCP/IP, SSH, or shared-directory exposure. Inside macOS 13+ guests, user-space processes use standard BSD `socket(AF_VSOCK, SOCK_STREAM, 0)`; on the host side, `Virtualization.framework` bridges connections via `VZVirtioSocketDevice` rather than host-native `AF_VSOCK`.
- **`launchd` execution context for `Virtualization.framework`.** Running `VZVirtualMachine` in a system `LaunchDaemon` with a non-root `UserName` fails because the process lacks both root privileges and a user session context for `Virtualization.framework` XPC / Secure Enclave subsystems. Headless macOS VM managers run either as a `LaunchDaemon` as `root` or as a `LaunchAgent` inside a logged-in user session (`gui/<uid>`).
- **Public OCI macOS+Xcode base images.** Cirrus Labs maintains MIT-licensed Packer templates (`cirruslabs/macos-image-templates`) and publishes free, publicly pullable OCI macOS+Xcode VM images on `ghcr.io/cirruslabs/macos-*-xcode` (Apple's EULA permits running them on Apple-branded hardware for development/testing). The OCI manifest carries `application/vnd.cirruslabs.tart.config.v1` (hardware model + metadata), `application/vnd.cirruslabs.tart.nvram.v1` (auxiliary storage), and parallel 512 MiB Apple-LZ4-compressed sparse disk chunks (`application/vnd.cirruslabs.tart.disk.v2`) with uncompressed size and digest annotations. These images ship with Setup Assistant completed, auto-login enabled, Homebrew, Xcode, iOS Simulator, passwordless `sudo`, and SSH (`admin`/`admin`).
- **Kernel NAT and `pf` firewall isolation.** `VZNATNetworkDeviceAttachment` attaches each VM to Apple's kernel `vmnet` NAT bridge (`bridge100+`, subnet `192.168.64.0/24` by default) at native network throughput with no root privileges required by the VM process itself. By default, guests can reach the host's IP services, the LAN, and the tailnet. macOS's `pf` packet filter isolates the `vmnet` subnet via an anchor (`/etc/pf.anchors/dev.hangar`) that allows DHCP (`udp port 67:68`) and blocks traffic from the VM subnet to `(self)`, RFC1918 (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), tailnet (`100.64.0.0/10`), link-local (`169.254.0.0/16`), and private/link-local IPv6 (`fc00::/7`, `fe80::/10`). Pinning guest DNS to public resolvers (`1.1.1.1`, `9.9.9.9`) avoids relying on the host's DNS relay on the bridge gateway and prevents LAN/tailnet name resolution inside jobs.

### Repository observations

- [internal/engine/engine.go](../internal/engine/engine.go) already separates the service from runner execution behind plain-data `Engine`, `Images`, and `HostChecker` interfaces designed to cross a process boundary.
- [internal/config/socket_darwin.go](../internal/config/socket_darwin.go) already sets macOS's default socket path to `/var/run/hangar/hangar.sock`, while [internal/serve/serve.go](../internal/serve/serve.go) currently accepts only `pool.engine = "docker"`.
- [internal/github/workflows.go](../internal/github/workflows.go) hardcodes `hostedLinuxPrefix = "ubuntu-"` and [internal/service/enable.go](../internal/service/enable.go) hardcodes `"ubuntu-latest"` in its caveat text; both assume a Linux pool.
- [internal/service/image.go](../internal/service/image.go) keys built images by `actions/runner` version alone (tracked separately as bug `hangar-r2d` for Dockerfile changes on tangerine).
- `hangar` is now public under the MIT License (PR #6), which unblocks publishing a formula to `markmals/homebrew-tap` (the pattern Mark's other CLIs such as `flights` follow in `.github/workflows/release.yml`, installed on Macs via `pkg` / Mise's `github:` backend or Homebrew bottles poured into `/opt/homebrew`).
- Firebird's preliminary `~/.dotfiles` setup (`mise/config.mac-mini.toml`, `docs/mac-mini.md`) configures an always-on headless M5 Pro Mac mini (64 GB RAM, 18-core CPU, 1 TB SSD, 10GbE) with FileVault on, auto-login off, `tailscaled` as a `LaunchDaemon`, and autonomous coding agents running as `orion` (with passwordless `sudo`).

### Relevant constraints and principles

- **Vision principles** ([VISION.md](../VISION.md)): private repositories only; hosted runner stays the fallback (`${{ vars.MACOS_RUNNER || 'macos-latest' }}`); GitHub schedules and hangar provisions; agent-first CLI contract; clean runners before warm caches; good neighbor on a shared host.
- **Platform rules** ([AGENTS.md](../AGENTS.md)): never mount a host path, volume, or socket into a runner; never share anything between jobs; never log, persist, or pass GitHub credentials (`JITConfig`, App key) in command arguments, plans, logs, or results; MIT License only.
- **Decision 0001** ([0001-go-core-and-swift-engines.md](../decisions/0001-go-core-and-swift-engines.md)): `hangar` remains a static `CGO_ENABLED=0` Go binary; virtual-machine engines live in one MIT-licensed Swift package built as a separate program driven by the Go service over stdin/stdout JSON requests and exit events.
- **Shared host constraint.** Autonomous coding agents run directly on `firebird` as `orion` and build locally on the same machine, so VM slots and per-VM memory/CPU limits must leave generous headroom for macOS and local agent work, and job VMs must not reach `firebird`'s local services.

### Quality bar

- Private repositories' macOS jobs — covering CLI/library builds (`mise`, Rust/Go/Node/SwiftPM), full Xcode macOS app builds, iOS Simulator tests, and Playwright/Chromium tests — pass on `firebird` as they do on `macos-latest`.
- Every job runs in a fresh APFS CoW clone of the runner VM image with a unique `VZMacMachineIdentifier` and MAC address, zero host filesystem mounts, and zero inbound network services; the clone is deleted when the job ends.
- No job can reach `firebird`'s own services (SSH, hangar `:2222`, local agent servers), the LAN gateway (web UI or DNS), or the tailnet, proven live by `hangar host check`.
- With 2 concurrent macOS VMs running, `firebird` stays responsive for local agent builds.
- An unfamiliar agent on a MacBook or on `firebird` discovers, enrolls, checks, and unenrolls repositories on `firebird` using the same `hangar` commands as `tangerine`.

### Remaining uncertainty

- **Root `LaunchDaemon` vs `orion` `LaunchAgent` for `VZVirtualMachine` + iOS Simulator.** Apple's documentation and community reports confirm non-root `LaunchDaemon`s fail with `Virtualization.framework`, but whether a root `LaunchDaemon` boots a macOS guest with working paravirtualized Metal / iOS Simulator before any host GUI login on macOS 26/27 requires empirical verification on Apple Silicon during early implementation (falling back to a `LaunchAgent` in `orion`'s `gui/501` session if required).
- **Host vs guest macOS version on Firebird.** `Virtualization.framework` requires guest macOS ≤ host macOS. Which macOS version ships on Firebird (macOS 26 Tahoe vs macOS 27) and the matching Cirrus Labs OCI tag (`ghcr.io/cirruslabs/macos-*-xcode`) must be confirmed when Firebird arrives.
- **macOS upgrades and `/etc/pf.conf`.** macOS point releases can reset `/etc/pf.conf`; the `dev.hangar.firewall` `LaunchDaemon` must ensure the `dev.hangar` anchor is loaded cleanly at every boot without depending on `/etc/pf.conf` edits surviving untouched, and `hangar host check` verifies the live result.
- **Guest VM slot release after abrupt termination.** Occasional XNU `hv_apple_isa_vm_quota` leaks have been reported when a VM process is killed abruptly rather than stopped cleanly; the Swift engine should request graceful guest shutdown (`requestStop`) before forceful `stop()` and surface `VZError.Code.virtualMachineLimitExceeded` clearly if encountered.

## Existing baseline

The closest baseline inside this repository is the `docker` engine ([internal/engine/docker/](../internal/engine/docker/)) and `deploy/` Linux packaging built in [proposal.0001](0001-run-linux-jobs-on-tangerine.md).

- **Worth preserving:** the `internal/engine` (`Engine`, `Images`, `HostChecker`) separation; single-writer service state in SQLite; Wish SSH API and local-only `keys *`; live firewall probing in `hangar host check` (proving `api.github.com` reachable and gateway/host/tailnet blocked); daily `actions/runner` image refresh; `repos enable` / `disable` dry-run and drain semantics; and side-by-side preview instances.
- **Incidental to Linux and must be generalized:** hardcoded `pool.engine == "docker"` in [internal/serve/serve.go](../internal/serve/serve.go); hardcoded `ubuntu-` prefix and `"ubuntu-latest"` caveat in [internal/github/workflows.go](../internal/github/workflows.go) and [internal/service/enable.go](../internal/service/enable.go); mandatory `pool.processes` (Linux cgroup PIDs limit); Linux-only `deploy/` and `mise run deploy` / `preview:*` tasks; and `image.go` identifying images solely by `actions/runner` version.

External prior art is `openai/tart` (formerly Cirrus Labs Tart, FSL-1.1-ALv2), which demonstrates APFS `clonefile` ephemeral macOS VMs, OCI chunked LZ4 base images, and `VZVirtioSocketDevice` guest agents (`tart-guest-agent`). Hangar honors Decision 0001 by implementing its own MIT-licensed Swift VM engine directly on `Virtualization.framework` rather than wrapping Tart, while consuming the public OCI macOS+Xcode base images directly.

## Proposed solution

Add a new engine, `macos-vm`, implemented by hangar's own MIT-licensed Swift package (`engine/vm/`, building the `hangar-vm` executable, signed with `com.apple.security.virtualization`) and driven by the Go `hangar` service over a versioned stdin/stdout JSON-lines protocol (`internal/engine/subprocess` / `internal/engine/macosvm`).

On `firebird`, `hangar service run` reads `/etc/hangar/config.toml` configured for `pool.label = "firebird"`, `pool.variable = "MACOS_RUNNER"`, `pool.engine = "macos-vm"`, `pool.slots = 2`, `pool.memory = "16GiB"`, `pool.cpus = 6`, and `pool.base_image = "ghcr.io/cirruslabs/macos-tahoe-xcode:latest"` (exact tag confirmed on arrival). When `hangar image build` (or the daily refresh) runs, `hangar-vm` ensures the configured OCI base image is pulled and cached locally on APFS, creates an instant APFS CoW clone, boots it briefly to install the latest `actions/runner` (`osx-arm64`), `mise`, Playwright/Chromium, and hangar's tiny vsock guest agent (`hangar-guest-agent`), pins guest DNS to `1.1.1.1` / `9.9.9.9`, disables SSH (`Remote Login`) in the baked image, shuts down cleanly, and promotes the bundle as the current runner image.

For each acquired job, `hangar-vm` APFS-clones the current runner image with a fresh `VZMacMachineIdentifier` and random MAC address, boots it headlessly with `VZNATNetworkDeviceAttachment` and `VZVirtioSocketDeviceConfiguration` (no shared host directories), delivers the one-time `JITConfig` to `hangar-guest-agent` over vsock (never written to disk), runs `actions/runner` inside the guest's auto-logged-in GUI session (so Xcode, iOS Simulator, and Playwright work), observes VM stop, emits an `exit` event to Go, and deletes the clone. A boot-time `pf` anchor (`/etc/pf.anchors/dev.hangar`) loaded by `dev.hangar.firewall` isolates the `vmnet` subnet so jobs reach the internet and nothing on the LAN, tailnet, or `firebird` itself — verified live by `hangar host check` running a probe inside a fresh macOS VM clone.

Releases build `darwin-arm64` archives on a macOS runner (bundling `hangar`, codesigned `hangar-vm`, and `hangar-guest-agent`) and publish a formula to `markmals/homebrew-tap` (matching Mark's other CLIs), so Macs install and upgrade `hangar` through `pkg` / Mise while `deploy/macos/` supplies the `launchd` plists, `pf` anchor, and reference config for `~/.dotfiles`.

```text
hangar hosts add firebird --address firebird                     → host recorded; pool "firebird" (engine macos-vm, 2 slots, MACOS_RUNNER)
hangar host check --host firebird                                → passes: Virtualization.framework, pf anchor, live VM firewall probe, base/runner image, credential, service
hangar image build --host firebird                               → pulls/caches OCI base once, APFS-clones, layers actions/runner + mise + Playwright + guest agent → built hangar-runner-macos:<ver>
hangar repos enable markmals/Boxie --host firebird               → receipt: enabled, scale set "firebird", MACOS_RUNNER=firebird
push to a pull request on markmals/Boxie                         → job runs in a fresh APFS-cloned macOS VM on firebird, clone deleted on exit
hangar jobs list                                                 → tangerine and firebird jobs side by side
```

## Detailed design

Only changes to existing contracts, code, and files are stated below; unchanged behavior stays as defined in the linked current sources.

### 1. Configuration ([deploy/config.toml](../deploy/config.toml), [internal/config/config.go](../internal/config/config.go))

- Add optional `pool.base_image` (string, default `""`): required when `pool.engine = "macos-vm"`, naming the OCI reference of the macOS+Xcode base image (for example `ghcr.io/cirruslabs/macos-tahoe-xcode:latest`); ignored by `docker`.
- Add optional `pool.engine_binary` (string, default `""`): path to the `hangar-vm` helper executable; when empty, `hangar` resolves `hangar-vm` beside its own executable (and in `../libexec/hangar-vm` for Homebrew/prefix layouts).
- Validate `pool.engine`: accept `"docker"` (Linux/macOS where Docker answers) and `"macos-vm"` (macOS arm64 only; startup fails with `INVALID_ARGUMENT` on unsupported platforms).
- Enforce Apple's 2-VM cap in validation: when `pool.engine == "macos-vm"`, `pool.slots` must be `1` or `2` (values `> 2` fail config validation explaining Apple's 2-macOS-VM limit).
- Make `pool.processes` optional / ignored for `macos-vm` (VMs enforce isolation at the kernel boundary rather than Linux cgroup PIDs; default `0` permitted for `macos-vm`, API `Limits.processes` reports `0` when unused).
- `pool.network` for `macos-vm` defaults to `"vmnet-nat"` (or names the `pf` anchor `"dev.hangar"`), remaining a non-empty string naming the network policy.
- `github.private_key_file`: on macOS, there is no systemd `$CREDENTIALS_DIRECTORY`, so `deploy/macos/config.toml` sets `private_key_file = "/etc/hangar/credentials/github-app-key"` (mode `0400`, readable only by the service user). Firebird reuses the existing `hangar-markmals` GitHub App (`app_client_id`, `installation_id`, and key stored in 1Password's Agentic Automation vault); scale sets are separated by pool label (`tangerine` vs `firebird`) and variable (`LINUX_RUNNER` vs `MACOS_RUNNER`).
- Add `deploy/macos/config.toml` as the macOS reference configuration with Firebird's defaults: `socket = "/var/run/hangar/hangar.sock"`, `state_dir = "/var/lib/hangar"`, `pool.label = "firebird"`, `pool.variable = "MACOS_RUNNER"`, `pool.engine = "macos-vm"`, `pool.slots = 2`, `pool.memory = "16GiB"`, `pool.cpus = 6`, `pool.job_timeout = "6h"`, `pool.image = "hangar-runner-macos"`, `pool.base_image = "ghcr.io/cirruslabs/macos-tahoe-xcode:latest"`, `pool.network = "dev.hangar"`.

### 2. Service wiring and workflow detection ([internal/serve/serve.go](../internal/serve/serve.go), [internal/github/workflows.go](../internal/github/workflows.go), [internal/service/enable.go](../internal/service/enable.go), [internal/service/image.go](../internal/service/image.go))

- [internal/serve/serve.go](../internal/serve/serve.go): select the engine from `cfg.Pool.Engine`. `"docker"` opens `internal/engine/docker`; `"macos-vm"` spawns the `hangar-vm` subprocess adapter (`internal/engine/vm`).
- [internal/github/workflows.go](../internal/github/workflows.go) and [internal/service/enable.go](../internal/service/enable.go): parameterize hosted-label prefix detection by pool platform rather than hardcoding `"ubuntu-"`. Pools with `pool.engine == "macos-vm"` (or `pool.variable == "MACOS_RUNNER"`) treat `macos-` literals in `runs-on` as `hardcoded` and name `macos-latest` in the `enableReceipt` caveat; `docker` pools keep `ubuntu-` and `ubuntu-latest`.
- [internal/service/image.go](../internal/service/image.go) & [openapi.yaml](../openapi.yaml): keep `GET /v1/image` and `POST /v1/image/build` backwards-compatible (`oasdiff breaking` passes with zero breaking changes). Update schema prose in `openapi.yaml` where descriptions currently say "Linux" or "container" only (`WorkflowFile`, `WorkflowUsage`, `Job.container`, `Pool.engine`, `HostCheck`), without renaming or removing any fields. Add an optional non-breaking query parameter `pullBase` (boolean, default `false`) on `POST /v1/image/build` (exposed as `hangar image build --pull-base`) to refresh the cached OCI base image before layering `actions/runner`, while default `hangar image build` and the daily auto-refresh reuse the cached local base image for the configured `pool.base_image` reference.

### 3. Go↔Swift engine wire protocol ([internal/engine/engine.go](../internal/engine/engine.go), new `internal/engine/vm/`)

- Implement `engine.Engine`, `engine.Images`, and `engine.HostChecker` in Go (`internal/engine/vm`) by spawning one long-lived `hangar-vm` subprocess per service lifetime and communicating over stdin/stdout with newline-delimited JSON (stderr carries structured diagnostic logs forwarded to `slog`; never write `JITConfig` to stderr, logs, command args, or disk).
- Protocol version `1` handshake on startup: Go sends `{"id":1,"method":"hello","params":{"protocolVersion":1,"pool":...,"stateDir":...,"baseImage":...,"image":...,"limits":...,"network":...}}`; `hangar-vm` verifies version compatibility and returns `{"id":1,"result":{"protocolVersion":1,"engine":"macos-vm"}}`.
- Request methods (1:1 with [internal/engine/engine.go](../internal/engine/engine.go)):
  - `start` (`spec`: `name`, `image`, `jitConfig`, `limits`, `network`, `labels`) → `Runner` (`name`, `id`, `labels`, `startedAt`). Returns once the VM has booted and `hangar-guest-agent` has acknowledged receiving `jitConfig` over vsock (or fails with a structured error if boot/handshake times out, cleaning up the clone).
  - `remove` (`name`) → `{}`. Requests graceful guest shutdown (`requestStop`) with a short grace window (e.g. 15 s), forces `stop()` if still running, waits for the VM object to release its hypervisor slot, and deletes the ephemeral clone directory. Removing an unknown runner succeeds idempotently.
  - `list` → `[]Runner`. Scans `<stateDir>/vms/runners/` for live or leftover VM clone metadata belonging to this pool so startup cleanup removes orphans after a crash or reboot.
  - `image.current`, `image.find` (`runnerVersion`), `image.build` (`runnerVersion`, `pullBase`) → `Image` (`reference`, `id`, `runnerVersion`, `builtAt`).
  - `check_host` (`targets`: `sshPort`, plus host LAN/gateway/tailnet addresses discovered in Go) → `[]Check` (`engine`, `network`, `firewall`, `image`).
  - `shutdown` → cleanly stops observing and terminates `hangar-vm`.
- Unsolicited server-to-client notifications (no `id`): `{"event":"exit","params":{"name":...,"id":...,"exitCode":...,"error":...}}`, delivered exactly once per started runner when the VM stops or `remove` completes.
- If `hangar-vm` crashes unexpectedly, the Go adapter marks all in-flight runners as exited with an error and surfaces the failure in `service status` / restarts or terminates the service cleanly so `launchd` recovers and sweeps leftover clones.

### 4. Swift VM engine (`engine/vm/` → `hangar-vm`)

- One Swift Package Manager package in `engine/vm/` (MIT-licensed, macOS 15+ / arm64, zero non-Apple dependencies for virtualization and LZ4 decompression via Apple's `Virtualization` and `Compression` frameworks), built as `hangar-vm` and codesigned with `com.apple.security.virtualization`.
- **State layout under `<stateDir>/vms/`** (must reside on an APFS volume):
  - `base/<digest>/`: cached OCI base VM bundle (`config.json`, `nvram.bin`, sparse `disk.img`, `manifest.json`).
  - `images/<pool.image>-<runnerVersion>-<buildHash>/`: baked runner VM bundles ready for instant cloning, with a `current` metadata pointer and automatic pruning of superseded images once no running VM references them.
  - `runners/<runner-name>/`: per-job APFS `clonefile` copy of `disk.img` and `nvram.bin`, plus fresh `machine-id.bin` (`VZMacMachineIdentifier`) and `metadata.json` (never containing `JITConfig`). Deleted completely on `remove` / exit.
- **OCI base puller** (implemented in Go under `internal/engine/vm/oci/` so HTTP/TLS/retry logic stays in the Go core and unit tests run on Linux CI as well as macOS; writes the extracted base bundle into `<stateDir>/vms/base/` for `hangar-vm` to APFS-clone):
  - Speaks standard OCI Registry v2 (GHCR anonymous bearer token + manifest fetch + parallel blob downloads).
  - Handles `application/vnd.cirruslabs.tart.config.v1`, `application/vnd.cirruslabs.tart.nvram.v1`, and `application/vnd.cirruslabs.tart.disk.v2` (parallel Apple-LZ4 / LZ4-frame chunk decompression written to sparse offsets on APFS, verifying per-chunk digest annotations).
- **VM boot and runner lifecycle:**
  - Configures `VZVirtualMachineConfiguration` with `VZMacOSBootLoader`, `VZMacPlatformConfiguration` (base `hardwareModel`, cloned `auxiliaryStorage`, fresh `VZMacMachineIdentifier` per job), `cpuCount` / `memorySize` from `Spec.Limits`, `VZMacGraphicsDeviceConfiguration` (1920×1080 paravirtualized display for CoreSimulator/Playwright), `VZVirtioBlockDeviceConfiguration` (cloned `disk.img`), `VZVirtioNetworkDeviceConfiguration` with `VZNATNetworkDeviceAttachment` and random locally administered MAC address, `VZVirtioSocketDeviceConfiguration` (vsock), and `VZVirtioEntropyDeviceConfiguration`.
  - Attaches **zero** `VZVirtioFileSystemDeviceConfiguration` (no host directories mounted into job VMs).
  - Opens a vsock listener/connection on a fixed port (e.g. `5000`) to `hangar-guest-agent` inside the guest, delivers a single JSON task payload (`{"mode":"runner","jitConfig":"..."}` or `{"mode":"probe","plan":{...}}`), receives completion/result JSON over vsock, and waits for guest shutdown (`guestDidStop`).
- **Image build (`image.build`):**
  - Ensures the base bundle for `pool.base_image` is present (pulling if absent or `pullBase == true`).
  - APFS-clones the base bundle into a temporary build directory and boots the build VM.
  - Connects to the base image's pre-configured SSH (`admin`/`admin` over the build VM's DHCP IP discovered from `/var/db/dhcpd_leases` by MAC address) to run `deploy/macos/provision-runner.sh`, which:
    1. Installs the requested `actions/runner` (`osx-arm64`) release into `/Users/admin/actions-runner`.
    2. Installs `mise` and Playwright's Chromium browser + dependencies (alongside the base image's Homebrew, Xcode, and iOS Simulator runtime).
    3. Installs `hangar-guest-agent` and its per-user `LaunchAgent` (`~/Library/LaunchAgents/dev.hangar.guest-agent.plist`) so it starts automatically in the guest's auto-logged-in GUI session on every boot.
    4. Pins guest network DNS servers to `1.1.1.1` and `9.9.9.9` (`networksetup -setdnsservers`).
    5. Disables SSH (`systemsetup -setremotelogin off`) and removes unneeded remote-access exposure so job VMs accept zero inbound network connections.
    6. Shuts down the build VM cleanly (`sudo shutdown -h now`).
  - Atomically promotes the built bundle under `<stateDir>/vms/images/` and records `Image` metadata (including base digest, `runnerVersion`, and provisioning script digest — avoiding `hangar-r2d` for macOS images).

### 5. Guest agent (`cmd/hangar-guest-agent`)

- A small `CGO_ENABLED=0` Go binary (`darwin/arm64`) built alongside `hangar` and embedded/installed into the macOS runner image during `image.build`.
- Launched automatically at boot inside the guest's auto-logged-in `admin` GUI session (`Aqua`), so CoreSimulator, Xcode, Keychain, and Playwright run with a live session context.
- Connects to the host over `AF_VSOCK` (`CID = VMADDR_CID_HOST (2)`, port `5000`), receives one JSON task:
  - **`runner` mode:** invokes `/Users/admin/actions-runner/run.sh --jitconfig <encoded>` (passing `JITConfig` in memory / stdin or argument only inside the ephemeral guest, never persisted to disk), captures exit code, reports `{"exitCode": N}` back over vsock, and triggers clean guest shutdown (`sudo shutdown -h now`).
  - **`probe` mode:** executes the exact `probePlan` JSON (reaching `https://api.github.com`, attempting connections to the host's gateway:80, gateway:53, LAN:445, LAN:sshPort, tailnet:sshPort), writes JSON results back over vsock, and shuts down cleanly.

### 6. Network isolation and host checks (`deploy/macos/hangar.pf`, `deploy/macos/dev.hangar.firewall.plist`, `HostChecker`)

- `deploy/macos/hangar.pf` (installed at `/etc/pf.anchors/dev.hangar`):
  - Applies to Apple's `vmnet` NAT subnet (`192.168.64.0/24` on `bridge` interfaces):
    - `pass quick on bridge inet proto udp from 192.168.64.0/24 port 68 to any port 67` (and `0.0.0.0` bootp discover) so guests obtain DHCP leases from `bootpd`.
    - `block drop quick on bridge inet from 192.168.64.0/24 to (self)` — blocks all traffic to every host address (bridge gateway DNS, SSH, hangar `:2222`, Samba, and local agent servers on `firebird`).
    - `block drop quick on bridge inet from 192.168.64.0/24 to { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10, 169.254.0.0/16 }` — blocks LAN, tailnet, and link-local ranges.
    - `block drop quick on bridge inet6 from any to { fc00::/7, fe80::/10 }` — blocks IPv6 private and link-local ranges.
- `deploy/macos/dev.hangar.firewall.plist`: a boot-time root `LaunchDaemon` that ensures `pf` is enabled and loads `/etc/pf.anchors/dev.hangar` via a self-contained wrapper (`pfctl -E` + anchor injection/load), surviving macOS upgrades even if `/etc/pf.conf` resets.
- `hangar host check` for `macos-vm` returns the same 6 checks (`engine`, `network`, `firewall`, `credential`, `image`, `service`):
  - `engine`: verifies Apple Silicon host, `hangar-vm` binary reachable and signed with `com.apple.security.virtualization`, and APFS volume for `stateDir`.
  - `network`: verifies `pf` is enabled and the `dev.hangar` anchor is loaded with non-empty rules.
  - `firewall`: if fewer than 2 macOS VMs are currently running, boots a short-lived APFS clone of the current runner image in `probe` mode and judges the results with the same `firewallVerdict` logic as `docker` (proving `api.github.com` reachable and gateway web/DNS, host LAN/SSH/Samba, and tailnet blocked). If both macOS VM slots are actively occupied by running jobs, reports `warn` ("skipped live probe: all 2 macOS VM slots are busy; retry when a slot is free") instead of failing with `VZError.Code.virtualMachineLimitExceeded`.
  - `image`: passes when a built runner image exists, warns until `hangar image build` completes.

### 7. Packaging, release, and Firebird deployment ([.github/workflows/release.yml](../.github/workflows/release.yml), [mise.toml](../mise.toml), `deploy/macos/`, [guides/setting-up-a-host.md](../guides/setting-up-a-host.md))

- **Release workflow** ([.github/workflows/release.yml](../.github/workflows/release.yml), [knope.toml](../knope.toml)):
  - Add a `macos-latest` build job that compiles `hangar` (`darwin-arm64`), `hangar-guest-agent` (`darwin-arm64`), and the Swift `hangar-vm` executable (codesigned with `com.apple.security.virtualization`), smoke-tests them, attests build provenance, and packages `hangar-<version>-darwin-arm64.tar.gz` containing `hangar`, `libexec/hangar-vm`, and `libexec/hangar-guest-agent`.
  - Add a `homebrew` job (exact same pattern as `markmals/flights`: gated on `vars.HOMEBREW_TAP == 'true'`, `environment: homebrew`, `secrets.HOMEBREW_TAP_TOKEN`) that generates and pushes `Formula/hangar.rb` to `markmals/homebrew-tap` pointing at the release's pre-compiled archives.
  - Macs (both MacBook and Firebird) install and upgrade `hangar` via `pkg` / Mise's `github:markmals/hangar` backend (or `brew:markmals/tap/hangar` poured into `/opt/homebrew`), matching every other CLI Mark maintains.
- **Host setup & `~/.dotfiles` integration** (`deploy/macos/`, [guides/setting-up-a-host.md](../guides/setting-up-a-host.md)):
  - Ship reference files in `deploy/macos/`: `config.toml`, `hangar.pf`, `dev.hangar.firewall.plist`, `dev.hangar.service.plist`, and `provision-runner.sh`.
  - Extend [guides/setting-up-a-host.md](../guides/setting-up-a-host.md) with a macOS host section covering `pkg`/Mise installation, wiring the `launchd` daemons and `pf` anchor into `~/.dotfiles` (`mise/config.mac-mini.toml`), placing `/etc/hangar/credentials/github-app-key` from 1Password, running `hangar host check`, and adding `firebird` from the MacBook (`hangar hosts add firebird --address firebird`).
  - Extend [guides/enrolling-a-repository.md](../guides/enrolling-a-repository.md) to cover enrolling repositories on `firebird` (`MACOS_RUNNER` / `macos-latest`) alongside `tangerine` (`LINUX_RUNNER` / `ubuntu-latest`).
  - Extend `mise run deploy` and `mise run preview:install` / `preview:remove` in [mise.toml](../mise.toml) to support macOS hosts (`--target macos` or auto-detected via remote `uname -s`) for iterating on unreleased PR builds on `firebird` without waiting for a release.

### 8. CLI & docs ([internal/registry/](../internal/registry/), `docs/cli.md`, [AGENTS.md](../AGENTS.md))

- Add `--pull-base` boolean flag (default `false`) to `image build` in `internal/registry` and regenerate `docs/cli.md`.
- Update `AGENTS.md` layout and preview instructions to document `engine/vm/`, `deploy/macos/`, and macOS previewing on `firebird`.

## Compatibility

No breaking changes to `openapi.yaml`, existing `hangar` clients, or tangerine's configuration or SQLite database:

- `oasdiff breaking` passes: `POST /v1/image/build` adds only an optional `pullBase` query parameter defaulting to `false`, and all existing fields keep their types and meanings.
- Existing `/etc/hangar/config.toml` files on tangerine continue working unchanged (`pool.engine = "docker"`, `pool.base_image` omitted).
- Existing `hangar` clients on Macs talk to both `tangerine` and `firebird` through the same v1 API and SSH transport.
- For repositories, enrollment on `firebird` is opt-in and reversible: workflows keep `macos-latest` as the default for `MACOS_RUNNER`, so unenrolling or stopping `firebird` returns macOS jobs to GitHub-hosted runners.

## Implications on adoption

- **Hardware & OS floor:** macOS runner hosts require Apple Silicon (M-series) on an APFS volume running macOS 15+ (matching `Virtualization.framework` macOS guest support).
- **Disk budget on Firebird:** Plan ~150–250 GB free on Firebird's 1 TB SSD (one ~70–90 GB cached OCI base image, one ~80–100 GB baked runner image, plus CoW write deltas for up to 2 concurrent jobs).
- **GitHub App:** Reuses `hangar-markmals` and its existing private key in 1Password's Agentic Automation vault — no new GitHub App creation needed.
- **Release workflow secrets:** Enabling automatic formula updates to `markmals/homebrew-tap` requires setting repository variable `HOMEBREW_TAP=true` and `HOMEBREW_TAP_TOKEN` in the `homebrew` environment (same setup as `markmals/flights`). Until set, the Homebrew job skips cleanly and Mise's `github:markmals/hangar` backend still installs the release archive.
- **Reversibility:** Fully reversible — `hangar repos disable <owner/repo> --host firebird --wait` removes `MACOS_RUNNER` and the `firebird` scale set, and unloading the two `launchd` plists plus deleting `/var/lib/hangar` removes hangar cleanly from `firebird`.

## Scope

- Go subprocess engine adapter (`internal/engine/vm/`), versioned JSON-lines stdio protocol, and OCI base image puller (`application/vnd.cirruslabs.tart.*` v1/v2 chunks).
- MIT-licensed Swift VM engine package (`engine/vm/` → `hangar-vm`) using `Virtualization.framework`, APFS `clonefile`, `VZNATNetworkDeviceAttachment`, and `VZVirtioSocketDevice`.
- Guest agent binary (`cmd/hangar-guest-agent`) speaking `AF_VSOCK` inside the macOS guest for runner execution and firewall probing.
- Config, service, and workflow-detection updates (`pool.engine = "macos-vm"`, `pool.base_image`, `pool.slots <= 2`, optional `pool.processes`, `macos-` workflow prefix, `image build --pull-base`).
- macOS firewall anchor (`deploy/macos/hangar.pf`), `launchd` plists (`dev.hangar.firewall.plist`, `dev.hangar.service.plist`), provisioning script (`deploy/macos/provision-runner.sh`), and `deploy/macos/config.toml`.
- Release workflow macOS build job (`darwin-arm64` archive with codesigned `hangar-vm` and `hangar-guest-agent`) and `markmals/homebrew-tap` formula publishing.
- Tests: wire protocol unit/contract tests against a fake `hangar-vm` subprocess, OCI chunk puller tests against a fake registry, config & workflow-detection tests, Swift package unit tests (`swift test`), and opt-in macOS VM integration tests (skipping cleanly on non-macOS or hosts without virtualization).
- Guides and docs updates (`guides/setting-up-a-host.md`, `guides/enrolling-a-repository.md`, `docs/cli.md`, `AGENTS.md`) and enrolling the nine `MACOS_RUNNER` repositories on `firebird` once installed.

### Out of scope

- **Linux arm64 runners via Apple Containerization on Firebird.** Deferred to a separate proposal so this change stays focused on macOS VMs; the `engine/vm/` Swift package created here is the home Containerization will join later.
- **Persistent build caches (DerivedData, SPM, Homebrew, Cargo) across jobs.** Clean runners before warm caches ([VISION.md](../VISION.md)); cross-job caching belongs to its own proposal.
- **Building macOS base images from Apple IPSW from scratch.** Pulling Cirrus Labs' public OCI macOS+Xcode images avoids fragile unattended Setup Assistant automation and Apple ID Xcode downloads.
- **Fixing `hangar-r2d` for the Docker engine on tangerine.** Already tracked as its own Beads item (`hangar-r2d`); the macOS engine avoids repeating it by incorporating base+script digests in image metadata.
- **Custom/per-job VM sizes or multiple pools per host.** One `[pool]` per service instance remains the model; multi-pool support is future work.

## Preview

- Artifact: installable `darwin-arm64` build (`hangar`, codesigned `hangar-vm`, `hangar-guest-agent`, `pf` anchor, and `launchd` plists) run as a side-by-side preview instance (`hangar-preview`, pool `firebird-preview`, `slots = 1`, SSH `:2223`, socket `/var/run/hangar-preview/hangar.sock`) on `firebird` once it arrives — and exercised locally on Mark's MacBook during early development before `firebird` is online. Mark authorizes their key (`hangar-preview keys add`), runs `hangar host check --host firebird-preview` (proving live VM firewall isolation), runs `hangar image build --host firebird-preview`, enrolls `markmals/hangar-sandbox`, and runs a macOS workflow job that verifies `xcodebuild`, iOS Simulator availability, `mise`, Playwright/Chromium, and LAN/tailnet/host isolation. Cleanup disables `markmals/hangar-sandbox`, removes `hangar-preview` and its cloned images, and forgets `firebird-preview` with `hangar hosts remove firebird-preview`.
- Reason: `Virtualization.framework` VM boot, `pf` firewall isolation, `AF_VSOCK` guest bootstrapping, and real GitHub scale set macOS job execution can only be verified on real Apple Silicon hardware against GitHub; a separate `firebird-preview` pool with 1 slot exercises the full lifecycle without disturbing production jobs or `tangerine`.

## Policies and decisions checked

- `policy.0001` ([0001-private-repositories-only.md](../policies/0001-private-repositories-only.md)) — Honored unchanged: `macos-vm` runs behind the exact same `repos enable` visibility check and per-runner 60-second privacy re-check in `internal/service`; no bypass option is added.
- `decision.0001` ([0001-go-core-and-swift-engines.md](../decisions/0001-go-core-and-swift-engines.md)) — Honored directly: `hangar` stays a static `CGO_ENABLED=0` Go binary, and `engine/vm/` establishes the single MIT-licensed Swift package built as a separate program (`hangar-vm`) driven over stdin/stdout JSON requests and exit events.
- `decision.0002` ([0002-remote-hosts-over-wish.md](../decisions/0002-remote-hosts-over-wish.md)) — Honored unchanged: `firebird` serves hangar's API over Wish SSH on `:2222` with local-only key authorization via `/var/run/hangar/hangar.sock`, never using macOS Remote Login for hangar API calls.
- `VISION.md` ([VISION.md](../VISION.md)) — Aligns with "macOS jobs on a Mac, one virtual machine per job" under Beyond the minimum and every design principle (private repos only, hosted fallback, scale sets, agent-first CLI, clean runners, good neighbor on a shared host).

## Future directions

- Adding Linux arm64 jobs to `engine/vm/` via Apple's Containerization framework so Firebird can run both macOS VMs and lightweight Linux VMs from the same Swift package.
- Optional per-repository persistent caches (e.g. Xcode DerivedData / SPM / Homebrew) exposed explicitly to CI jobs and excluded from release workflows.
- Automatic base-image freshness warnings in `hangar service status` or `host check` when the upstream OCI digest on `ghcr.io/cirruslabs/macos-*-xcode` changes.

## Alternatives considered

- **Wrap `openai/tart` (Cirrus Labs Tart) from a Go engine** — Faster initial bring-up, but introduces an external non-OSI runtime dependency (FSL-1.1-ALv2) and diverges from [decision.0001](../decisions/0001-go-core-and-swift-engines.md)'s shared Swift VM engine package. Mark chose to honor Decision 0001.
- **User-space virtual network (`VZFileHandleNetworkDeviceAttachment` + embedded Go gVisor netstack)** — Avoids `pf` rules and root firewall setup and eliminates shared `bridge100` exposure, but adds a user-space TCP/IP stack dependency and caps throughput below Firebird's 10GbE kernel path. Mark chose native `VZNATNetworkDeviceAttachment` + a `pf` anchor mirroring tangerine's `nftables` design.
- **Install macOS from Apple IPSW via `VZMacOSInstaller` from scratch** — Zero dependency on Cirrus Labs' OCI images, but Apple provides no official headless API for macOS Setup Assistant, and automating Xcode + iOS Simulator installation requires Apple ID session management and 30–60+ minutes per update. Mark chose pulling public OCI macOS+Xcode images and layering hangar on top via APFS clones.
- **Standalone macOS `.pkg` or ad-hoc tarball deployment** — Diverges from how Mark distributes and updates all other personal CLIs (`pkg` / Mise `github:` backend + `markmals/homebrew-tap` pre-compiled bottles + `~/.dotfiles` service management).

## Open questions

- [NEEDS CLARIFICATION: Should `hangar service run` on `firebird` target a root `LaunchDaemon` first (starting right after FileVault SSH unlock alongside `tailscaled`, falling back to an `orion` `LaunchAgent` only if `Virtualization.framework` + iOS Simulator requires a host GUI session), or do you prefer running it as an `orion` `LaunchAgent` from the start?]
- [NEEDS CLARIFICATION: Confirm the exact initial `pool.base_image` OCI tag (e.g. `ghcr.io/cirruslabs/macos-tahoe-xcode:latest` vs a pinned Xcode/macOS version tag) once Firebird's shipping macOS version is known, and confirm whether `hangar image build` should reuse the cached base by default and refresh it only with `--pull-base`.]
