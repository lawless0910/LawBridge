#!/bin/sh
# Run as root, through sudo or doas, by the client's uninstall command:
# sweep, then remove everything install.sh put on the server (spec 8.1).
# Refuses while a session is running. The last line printed tells the app
# the result.
set -u
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
guard=/usr/local/sbin/proxy-guard

[ "$(id -u)" = 0 ] || {
	echo "PROXY-UNINSTALL-ERR not running as root"
	exit 1
}
fail() {
	echo "PROXY-UNINSTALL-ERR $*"
	exit 1
}
if [ -x "$guard" ]; then
	out=$("$guard" sweep 2>&1)
	case $out in
	*"SWEPT ok"*) ;;
	*) fail "sweep failed: $out" ;;
	esac
fi
systemd=no
[ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1 && systemd=yes

# An older version used other names: let its guard put the server back
# (it refuses while one of its sessions runs), then remove it.
old=/usr/local/sbin/lawbridge-guard
if [ -e "$old" ]; then
	if [ -x "$old" ]; then
		out=$("$old" sweep 2>&1) || true
		case $out in
		*"SWEPT ok"*) ;;
		*) fail "the older guard could not clean up: $out" ;;
		esac
	fi
	[ $systemd = no ] || systemctl disable lawbridge-sweep.service >/dev/null 2>&1 || true
	rm -f /etc/systemd/system/lawbridge-sweep.service /etc/sudoers.d/lawbridge "$old"
	rm -rf /var/lib/lawbridge /run/lawbridge
fi

# Boot hooks, whichever install.sh chose.
if [ -f /etc/systemd/system/proxy-sweep.service ]; then
	[ $systemd = no ] || systemctl disable proxy-sweep.service >/dev/null 2>&1
	rm -f /etc/systemd/system/proxy-sweep.service
	[ $systemd = no ] || systemctl daemon-reload >/dev/null 2>&1
fi
if [ -f /etc/init.d/proxy-sweep ]; then
	command -v rc-update >/dev/null 2>&1 && rc-update del proxy-sweep default >/dev/null 2>&1
	rm -f /etc/init.d/proxy-sweep
fi
rm -f /etc/cron.d/proxy-sweep

# sudo / doas rules.
rm -f /etc/sudoers.d/proxy-guard /etc/doas.d/proxy-guard.conf
if [ -f /etc/doas.conf ] && grep -q '^# BEGIN proxy-guard$' /etc/doas.conf; then
	tmp=$(mktemp /etc/.doas.proxy.XXXXXX)
	awk '/^# BEGIN proxy-guard$/ { skip = 1; next } /^# END proxy-guard$/ { skip = 0; next } !skip' /etc/doas.conf >"$tmp"
	chmod 0400 "$tmp"
	mv -f "$tmp" /etc/doas.conf
fi

rm -f "$guard"
rm -rf /var/lib/proxy-guard /run/proxy-guard
echo "PROXY-UNINSTALL-OK"
