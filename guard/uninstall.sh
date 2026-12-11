#!/bin/sh
# Run as root, through sudo, by `lawbridge uninstall`: sweep, then remove
# everything install.sh put on the server (spec 8.1). Refuses while a
# session is running. The last line printed tells the app the result.
set -u
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
guard=/usr/local/sbin/lawbridge-guard

[ "$(id -u)" = 0 ] || {
	echo "LAWBRIDGE-UNINSTALL-ERR not running as root"
	exit 1
}
if [ -x "$guard" ]; then
	out=$("$guard" sweep 2>&1)
	case $out in
	*"SWEPT ok"*) ;;
	*)
		echo "LAWBRIDGE-UNINSTALL-ERR sweep failed: $out"
		exit 1
		;;
	esac
fi
systemctl disable lawbridge-sweep.service >/dev/null 2>&1
rm -f /etc/systemd/system/lawbridge-sweep.service /etc/sudoers.d/lawbridge "$guard"
systemctl daemon-reload >/dev/null 2>&1
rm -rf /var/lib/lawbridge /run/lawbridge
echo "LAWBRIDGE-UNINSTALL-OK"
