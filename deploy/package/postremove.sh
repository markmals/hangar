#!/bin/sh
# The .deb's postrm: forget the removed unit files.
set -e

case "$1" in
remove | purge) ;;
*) exit 0 ;;
esac

[ -d /run/systemd/system ] || exit 0
systemctl daemon-reload
