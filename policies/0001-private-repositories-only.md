---
id: policy.0001
title: Private Repositories Only
status: active
established-by: proposal.0001
---

# Private Repositories Only

## Introduction

Hangar runs GitHub Actions jobs on Mark's own machines. This policy settles which repositories it may serve, so that no change to hangar ever lets a stranger's code run on that hardware.

## The rule

Hangar must never enroll or serve a public repository, and must confirm a repository is still private before starting each runner for it.

## Why this exists

A self-hosted runner on a public repository runs the workflow of any pull request from any fork, so anyone on the internet could run code on tangerine, inside the home network. GitHub recommends against it ([Security hardening for GitHub Actions](https://docs.github.com/en/actions/security-for-github-actions/security-guides/security-hardening-for-github-actions#hardening-for-self-hosted-runners)). Public repositories already get GitHub's hosted runners for free, so serving them gains nothing.

A repository can change visibility after it was enrolled. Checking only at enrollment would leave a repository made public yesterday running pull requests from forks today.

## What it applies to

- Applies to: `hangar repos enable`, every runner the service starts, and any future way of enrolling repositories, such as automatic enrollment of an organization's new repositories.
- Applies to: internal repositories, which are not private and are refused the same way.
- Does not apply to: reading a public repository's metadata, as `hangar repos list` does, or taking a public repository out with `hangar repos disable`.

## Enforcement

- Tier: check
- Mechanism: `repos enable` refuses a public, internal or archived repository with `PRECONDITION_FAILED` before it changes anything. Before starting a runner, the service confirms the repository is private from an answer at most 60 seconds old; a repository found public is disabled at once, its jobs get no runner, and the refusal appears in `hangar service status`. The service's tests cover both, and `mise run check` runs them.

## How to comply

1. Route every new way of enrolling a repository through the same visibility check `repos enable` uses.
2. Keep the per-runner re-check on every path that starts a runner, including future engines.
3. Never add an option that bypasses either check. A public repository that needs more CI belongs on GitHub's hosted runners.
