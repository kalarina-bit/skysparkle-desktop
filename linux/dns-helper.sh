#!/bin/sh
# Skysparkle DNS helper. Runs as root through pkexec and does one thing: points
# systemd-resolved at the local Skysparkle server ("on") or takes that back ("off").
#
#   dns-helper on 127.0.0.153:5300 <pid of the app>
#   dns-helper off
#
# The setting lives in /run, so a reboot always clears it. While it is on, a small
# guard unit watches the app: if the app dies without turning protection off,
# the guard removes the setting within seconds and the computer keeps working DNS.
set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
DIR=/run/systemd/resolved.conf.d
CONF=$DIR/skysparkle.conf
GUARD=skysparkle-dns-guard

restart_resolved() { systemctl restart systemd-resolved.service; }

case "${1:-}" in
on)
	addr=${2:-}
	pid=${3:-}
	echo "$addr" | grep -Eq '^127\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}:[0-9]{2,5}$' || { echo "bad address" >&2; exit 2; }
	echo "$pid" | grep -Eq '^[0-9]{1,10}$' && [ -d "/proc/$pid" ] || { echo "bad pid" >&2; exit 2; }
	systemctl is-active --quiet systemd-resolved.service || { echo "no_resolved" >&2; exit 3; }
	systemctl stop "$GUARD.service" 2>/dev/null || true
	mkdir -p "$DIR"
	printf '# Written by Skysparkle DNS; removed when protection is turned off.\n[Resolve]\nDNS=%s\nDomains=~.\nDNSOverTLS=no\nDNSSEC=no\n' "$addr" >"$CONF.tmp"
	mv -f "$CONF.tmp" "$CONF"
	restart_resolved
	systemd-run --quiet --collect --unit="$GUARD" /bin/sh -c \
		'while kill -0 "$1" 2>/dev/null; do sleep 3; done; rm -f "$2"; systemctl restart systemd-resolved.service' \
		guard "$pid" "$CONF" || true
	;;
off)
	systemctl stop "$GUARD.service" 2>/dev/null || true
	if [ -e "$CONF" ]; then
		rm -f "$CONF"
		if systemctl is-active --quiet systemd-resolved.service; then restart_resolved; fi
	fi
	;;
*)
	echo "usage: $0 on ADDRESS:PORT PID | off" >&2
	exit 2
	;;
esac
