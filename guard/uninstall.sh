#!/bin/sh
# Run as root, through sudo, by the client's uninstall command: sweep, then remove
# everything install.sh put on the server (spec 8.1). Refuses while a
# session is running. The last line printed tells the app the result.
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
	*)
		echo "PROXY-UNINSTALL-ERR sweep failed: $out"
		exit 1
		;;
	esac
fi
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
	systemctl disable lawbridge-sweep.service >/dev/null 2>&1 || true
	rm -f /etc/systemd/system/lawbridge-sweep.service /etc/sudoers.d/lawbridge "$old"
	rm -rf /var/lib/lawbridge /run/lawbridge
fi

systemctl disable proxy-sweep.service >/dev/null 2>&1
rm -f /etc/systemd/system/proxy-sweep.service /etc/sudoers.d/proxy-guard "$guard"
systemctl daemon-reload >/dev/null 2>&1
rm -rf /var/lib/proxy-guard /run/proxy-guard
echo "PROXY-UNINSTALL-OK"
