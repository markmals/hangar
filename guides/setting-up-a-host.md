---
id: guide.setting-up-a-host
title: Setting Up a Host
---

# Setting Up a Host

## What it does

A host is a machine that runs the hangar service: tangerine, an Ubuntu machine with Docker. The service holds one scale set session per enrolled repository, runs each job GitHub assigns in a fresh container, and answers the `hangar` command, both on the host itself and from other machines over SSH. This guide creates the GitHub App the service acts as, installs the service, checks the host, and connects a Mac.

The service's settings are documented key by key in [`deploy/config.toml`](../deploy/config.toml), which the package installs as `/etc/hangar/config.toml`. Why other machines reach the service through its own SSH server is recorded in [Remote Hosts Over Wish](../decisions/0002-remote-hosts-over-wish.md). The commands' exact contracts are in the [command reference](../docs/cli.md).

## How to use it

### 1. Create the GitHub App (once)

The App, named `hangar-markmals` (GitHub reserves `hangar` for another account), is the only credential the service uses. Its permissions are in [`deploy/github-app.json`](../deploy/github-app.json): Administration (read and write) to register scale sets, Variables (read and write) to set `LINUX_RUNNER`, Contents (read) to read workflow files, and Metadata (read). It has no webhook.

From a checkout of this repository on a Mac, open GitHub's manifest form:

```sh
manifest=$(jq -c . deploy/github-app.json)
printf '<form action="https://github.com/settings/apps/new" method="post"><input type="hidden" name="manifest" value=%s><button>Create the hangar App</button></form>\n' "'$manifest'" > /tmp/hangar-app.html
open /tmp/hangar-app.html
```

Press the button, then **Create GitHub App for markmals**. GitHub redirects to the repository with `?code=…` in the address bar. Within an hour, exchange that code for the App's credentials and keep the private key in 1Password's Agentic Automation vault:

```sh
gh api -X POST /app-manifests/<code>/conversions > /tmp/hangar-app.json
jq -r .client_id /tmp/hangar-app.json
jq -r .pem /tmp/hangar-app.json > /tmp/hangar-app.pem
op document create /tmp/hangar-app.pem --vault "Agentic Automation" --title "hangar GitHub App private key" && rm /tmp/hangar-app.json /tmp/hangar-app.pem
```

Note the client ID. GitHub returns this key only once: if it is lost, open the App's settings, then **Credentials**, **Key pairs**, **New key**, which downloads a new one, and delete the lost key there. Then install the App: open `https://github.com/apps/hangar-markmals/installations/new`, choose the markmals account and **All repositories**, and install. The installation's settings page address ends in its installation ID, `https://github.com/settings/installations/<installation-id>`; note it.

### 2. Install the package on the host

Every release is also an apt repository, signed with the key in [`deploy/apt/hangar.asc`](../deploy/apt/hangar.asc), whose fingerprint is `DE9E 865D 6DF5 FEC8 03C3 543A 1BBA 8C42 5701 4B8F`. Add it on the host and install the package; this needs root:

```sh
sudo curl -fsSL -o /etc/apt/keyrings/hangar.asc https://raw.githubusercontent.com/markmals/hangar/main/deploy/apt/hangar.asc
printf 'Types: deb\nURIs: https://github.com/markmals/hangar/releases/latest/download/\nSuites: ./\nSigned-By: /etc/apt/keyrings/hangar.asc\n' | sudo tee /etc/apt/sources.list.d/hangar.sources
sudo apt update
sudo apt install hangar
```

The repository always offers the latest release, so `sudo apt upgrade` installs each new one. The package installs `/usr/bin/hangar`, creates the `hangar` user and group (with `hangar` in `docker`), loads the runner firewall (`hangar-firewall.service`), and enables `hangar.service` without starting it.

### 3. Configure and start the service

Place the App's private key where the unit loads it as a systemd credential, readable only by the service. With the 1Password CLI signed in on the host:

```sh
op document get "hangar GitHub App private key" --vault "Agentic Automation" | sudo install -m 0600 -o root -g root /dev/stdin /etc/hangar/credentials/github-app-key
```

Edit `/etc/hangar/config.toml` and set `app_client_id` and `installation_id` under `[github]`. The pool's defaults are tangerine's agreed limits: 2 jobs at once, each with 6 GiB of memory, 10 CPUs and 4,096 processes.

Let your own user use the service's socket, then start it:

```sh
sudo usermod -aG hangar "$USER"
sudo systemctl start hangar
```

Log out and back in for the group to apply. On first start the service builds the runner image for the latest actions/runner release, which takes a few minutes.

### 4. Check the host

```sh
hangar host check
```

Each check passes, warns or fails, and a check that does not pass names its repair. `firewall` starts a probe container on the runner network: it must reach `https://api.github.com` and must fail to reach the LAN gateway, the host's Samba port, the service's SSH port and a tailnet address. `image` warns until the first image is built; `hangar image build` builds it now.

### 5. Connect a Mac

Install the command on the Mac:

```sh
mise use -g github:markmals/hangar
```

Authorize the Mac's key on the host. Over your normal SSH login, from the Mac:

```sh
ssh tangerine hangar keys add mark-mac --public-key - < ~/.ssh/id_ed25519.pub
```

On the host, read the service's host key fingerprint from `ssh.hostKeyFingerprint` in the local host's entry:

```sh
hangar context show
```

Then record the host on the Mac, checking that fingerprint:

```sh
hangar hosts add tangerine --address tangerine --fingerprint <SHA256:…>
```

The receipt shows the service's version and pool. From now on every command on the Mac reaches tangerine; with several hosts recorded, name one with `--host tangerine` or `HANGAR_HOST=tangerine`. Continue with [Enrolling a Repository](enrolling-a-repository.md).

## Worked example

```sh
hangar hosts add tangerine --address tangerine --fingerprint SHA256:7q1sTj0P3zZ0bq2bQkqvZ0f3n5Yw2m8VYxM3p1u2y4c
```

```json
{
    "target": "tangerine",
    "dryRun": false,
    "outcome": "added",
    "host": {
        "name": "tangerine",
        "address": "tangerine",
        "port": 2222,
        "hostKeyType": "ssh-ed25519",
        "hostKeyFingerprint": "SHA256:7q1sTj0P3zZ0bq2bQkqvZ0f3n5Yw2m8VYxM3p1u2y4c"
    },
    "service": { "version": "0.1.0", "apiVersion": 1 },
    "pool": {
        "label": "tangerine",
        "variable": "LINUX_RUNNER",
        "engine": "docker",
        "slots": 2,
        "limits": {
            "memoryBytes": 6442450944,
            "cpus": 10,
            "processes": 4096,
            "jobTimeoutSeconds": 21600
        }
    },
    "caveats": []
}
```

## Limits and edge cases

- **Keys** are managed only on the host itself: `hangar keys add`, `keys list` and `keys remove` go through the local socket, so a key can never authorize another. An authorized key can use every other operation, and changes made with it carry its name as `actor`. `hangar keys remove <name>` revokes a key at once.
- **A refused key.** `hosts add` (and any later command) fails with `PRECONDITION_FAILED` when the host does not authorize the key ssh offers; `details.keys` lists the fingerprints it tried, and the suggestion is the `hangar keys add` command to run on the host.
- **A changed host key** is always a failure, naming both fingerprints. If the host was reinstalled, compare the new fingerprint with `hangar context show` on the host, then `hangar hosts remove tangerine` and add it again.
- **The command reaches the host through the system `ssh`** as user `hangar` on port 2222, so `~/.ssh/config` supplies the address's host name, identity and agent. Nothing prompts: an agent that asks for Touch ID fails instead of hanging, so give agents a key of their own that loads without it.
- **Network.** The host's port 2222 must be reachable from the LAN or the tailnet. Nothing of hangar's is exposed to the internet.
- **The firewall.** If `host check` reports `firewall` failing, `sudo systemctl reload hangar-firewall` reloads the rules; the service refuses nothing on its own, so fix it before enrolling repositories.
- **Upgrading** is `sudo apt upgrade` once a release is out; the service restarts, running jobs get the configured stop grace (10 minutes) to finish, and queued jobs wait for it.
- **Removing hangar.** Take each repository out (`hangar repos disable <owner/repo> --wait`), then `sudo apt remove hangar`, delete `/etc/apt/sources.list.d/hangar.sources` and `/etc/apt/keyrings/hangar.asc`, and delete the App in GitHub's settings.
