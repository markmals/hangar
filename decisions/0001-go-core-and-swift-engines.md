---
id: decision.0001
title: Go Core and Swift Engines
status: accepted
established-by: proposal.0001
---

# Go Core and Swift Engines

## Summary

Hangar's service and command are written in Go, for GitHub's own scale set client and Wish. Engines that run virtual machines are one Swift package built as a separate program the Go service drives, because Apple's virtualization APIs and Containerization are Swift.

## Context

Hangar talks to GitHub's runner scale set service, a public preview whose protocol is documented only by its Go client, [actions/scaleset](https://github.com/actions/scaleset), the same code Actions Runner Controller uses. It also serves its API over SSH to other machines, which [Wish](https://github.com/charmbracelet/wish) does in a few lines of Go.

Later, a Mac mini runs macOS jobs in macOS virtual machines and Linux jobs in Apple's [Containerization](https://github.com/apple/containerization). Both need Virtualization.framework, and Containerization is a Swift package. Containerization also has a young Linux backend on KVM that could one day run tangerine's jobs in a kernel per job. Mark's other command-line tools are Rust, which has neither a scale set client nor Apple's virtualization bindings.

## Decision

The `hangar` binary, both service and command, is Go, statically linked with `CGO_ENABLED=0` for `linux-amd64` and `darwin-arm64`. It uses `github.com/actions/scaleset` for scale sets, Wish for its SSH server, Cobra under Fang for arguments, oapi-codegen for its API, and pure-Go SQLite for state.

Runner engines sit behind the `internal/engine` interface. The `docker` engine is built into the Go binary. Every engine that runs virtual machines is one Swift package, built as a separate program the service drives over standard input and output with requests that return JSON and exit events. The Go interface carries nothing a process boundary could not.

## Rationale

The scale set protocol is a moving preview. Using GitHub's own client means hangar follows its fixes instead of reimplementing them from reading Go source, and pinning a release controls when interface changes arrive. Hangar's capacity sharing needs v0.5.0 of that client, which lets the caller decide which available jobs to acquire; v0.5.0 requires Go 1.27.

Virtual machines on a Mac can only come from Swift, so the Swift code goes where it is needed and no further. One engine program, rather than an engine per guest kind, keeps every virtual machine hangar runs in one package, on macOS through Virtualization.framework and on Linux through Containerization's KVM backend once it matures.

## Alternatives considered

- Everything in Swift — one language, but a hand-written client for the scale set preview (no Swift port exists), an SSH server built on swift-nio-ssh's low-level primitives, and tangerine's first job waiting on Containerization's Linux backend or a community Swift Docker client.
- Rust with a hand-written scale set client — consistent with Mark's other CLIs, but the protocol is documented only by the Go client, and Rust still needs Swift for the Mac's virtual machines.
- A fork of Containerization that also runs macOS guests — a macOS guest shares only the hypervisor layer with Containerization's Linux containers, and a fork means merging a repository Apple pushes to daily. A package of hangar's own beside Containerization does the same without the fork.

## Consequences

### Good

- Scale set fixes and protocol changes arrive by bumping one dependency.
- One static binary per platform, with no runtime to install on tangerine or the Mac.
- The engine boundary lets a virtual-machine engine replace `docker` on tangerine without touching scale sets, capacity, the API or the SSH server.

### Bad

- Two languages once the Mac mini arrives, with a wire protocol between them to version and test.
- Hangar is Mark's only Go command-line tool among Rust ones, so conventions from those projects do not carry over.
- Hangar follows the scale set client's Go version: v0.5.0 needs Go 1.27, newer than Mark's other Go project pins.
