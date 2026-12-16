#!/bin/sh
# The .deb's postinst: create the hangar user, load the firewall rules, and restart a running
# service on the new binary.
set -e

case "$1" in
configure | abort-upgrade | abort-deconfigure | abort-remove) ;;
*) exit 0 ;;
esac

systemd-sysusers hangar.conf

# Installing into an image or a chroot: systemd is not running, so only record what to enable.
if [ ! -d /run/systemd/system ]; then
    systemctl enable hangar-firewall.service hangar.service
    exit 0
fi

systemctl daemon-reload
systemctl enable hangar-firewall.service hangar.service
# Loads the rules, or applies an upgraded rules file to the loaded ones without a gap.
systemctl reload-or-restart hangar-firewall.service
# An upgrade restarts the running service. A fresh install leaves it stopped until the App's
# key and IDs are in place (guides/setting-up-a-host.md).
systemctl try-restart hangar.service
