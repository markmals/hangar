#!/bin/sh
# Installs a pull request's build as the preview instance, hangar-preview, from the files beside
# this script. `mise run preview:install` copies them to the host and runs this as root. The .deb
# also upgrades the host's own hangar package; the preview's configuration, key and state live
# apart from it.
set -eu

here=$(cd "$(dirname "$0")" && pwd)

# `--reinstall`: builds between releases share a version, and apt skips a version it has.
apt-get install --yes --reinstall --allow-downgrades "$here"/hangar_*_amd64.deb

install -d -m 0755 /etc/hangar-preview
install -d -m 0700 /etc/hangar-preview/credentials
# An earlier install's file holds the App IDs; keep it.
if [ ! -e /etc/hangar-preview/config.toml ]; then
    install -m 0644 "$here/config.toml" /etc/hangar-preview/config.toml
fi
install -m 0644 "$here/hangar-preview.service" /etc/systemd/system/hangar-preview.service
install -m 0755 "$here/hangar-preview" /usr/local/bin/hangar-preview
systemctl daemon-reload
systemctl enable hangar-preview.service

missing=""
if [ ! -s /etc/hangar-preview/credentials/github-app-key ]; then
    missing="$missing
  - the App's private key (PEM) at /etc/hangar-preview/credentials/github-app-key, mode 0600"
fi
if grep -Eq '^(app_client_id = ""|installation_id = 0)$' /etc/hangar-preview/config.toml; then
    missing="$missing
  - github.app_client_id and github.installation_id in /etc/hangar-preview/config.toml"
fi
if [ -n "$missing" ]; then
    printf 'hangar-preview is installed but not started. It needs:%s\nThen start it: sudo systemctl restart hangar-preview\n' "$missing" >&2
    exit 3
fi

systemctl restart hangar-preview.service
echo "hangar-preview started. Check it with: hangar-preview service status"
