#!/bin/sh
# The .deb's prerm: removing the package stops the service, then drops the firewall rules. An
# upgrade leaves both running; the new postinst restarts the service.
set -e

[ "$1" = remove ] || exit 0

if [ ! -d /run/systemd/system ]; then
    systemctl disable hangar.service hangar-firewall.service
    exit 0
fi

systemctl disable --now hangar.service hangar-firewall.service
