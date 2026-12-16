#!/bin/sh
# Removes the preview instance, hangar-preview, from this host. `mise run preview:remove` copies
# this script to the host and runs it as root. It first takes every repository the preview
# enrolled out of its pool, so no scale set outlives it, then removes its unit, command,
# configuration, key, state and runner images. The hangar package itself stays installed.
set -eu

if systemctl is-active --quiet hangar-preview.service; then
    enrolled=$(hangar-preview repos list --enrolled --host local --limit 100)
    for repo in $(printf '%s\n' "$enrolled" | grep -o '"repository": *"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/'); do
        hangar-preview repos disable "$repo" --host local --wait --timeout 15m >/dev/null
        echo "disabled $repo"
    done
fi

if [ -e /etc/systemd/system/hangar-preview.service ]; then
    systemctl disable --now hangar-preview.service
fi
rm -f /etc/systemd/system/hangar-preview.service /usr/local/bin/hangar-preview
systemctl daemon-reload
rm -rf /etc/hangar-preview /var/lib/hangar-preview

images=$(docker image ls --format '{{.Repository}}:{{.Tag}}' hangar-preview-runner)
if [ -n "$images" ]; then
    # shellcheck disable=SC2086 # one image reference per word
    docker image rm $images >/dev/null
fi

echo "hangar-preview removed"
