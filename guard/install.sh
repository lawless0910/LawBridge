#!/bin/sh
# Run as root, through sudo, by the client's install command (spec 8.1):
#
#   sh install.sh STAGE USER SHA256
#
# STAGE holds proxy-guard and proxy-sweep.service as uploaded by the
# app; SHA256 is the checksum the app expects for proxy-guard. USER may
# then run "proxy-guard start|status|sweep" through sudo without a
# password, and nothing else. The last line printed tells the app the result.
set -eu
umask 022
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
stage=$1 user=$2 want=$3
guard=/usr/local/sbin/proxy-guard
sudoers=/etc/sudoers.d/proxy-guard
unit=/etc/systemd/system/proxy-sweep.service

fail() {
	echo "PROXY-INSTALL-ERR $*"
	exit 1
}

[ "$(id -u)" = 0 ] || fail "not running as root"
case $user in '' | *[!a-z0-9_.-]* | [!a-z_]*) fail "unusable user name" ;; esac
case $want in *[!0-9a-f]*) fail "bad checksum" ;; esac
[ ${#want} = 64 ] || fail "bad checksum"
command -v visudo >/dev/null 2>&1 || fail "visudo not found"
command -v systemctl >/dev/null 2>&1 || fail "systemd is required"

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

# The guard: check what landed before putting it in place.
install -d -o root -g root -m 0755 /usr/local/sbin
install -o root -g root -m 0755 "$stage/proxy-guard" "$guard.new"
got=$(sha256sum "$guard.new" | cut -d' ' -f1)
if [ "$got" != "$want" ]; then
	rm -f "$guard.new"
	fail "guard checksum mismatch after copying"
fi
mv -f "$guard.new" "$guard"

# sudoers: one line per user, checked by visudo before it is used. Files
# whose name has a dot are ignored by sudo, so the temporary one is inert.
tmp=$(mktemp /etc/sudoers.d/.proxy.XXXXXX)
write_sudoers() { # with-requiretty: yes|no
	{
		if [ "$1" = yes ]; then
			echo 'Defaults!/usr/local/sbin/proxy-guard !requiretty'
		fi
		if [ -f "$sudoers" ]; then
			grep -E '^[a-z_][a-z0-9_.-]* ALL=\(root\) NOPASSWD: /usr/local/sbin/proxy-guard start, ' "$sudoers" |
				grep -v "^$user " || true
		fi
		echo "$user ALL=(root) NOPASSWD: $guard start, $guard status, $guard sweep"
	} >"$tmp"
	chmod 0440 "$tmp"
}
# "!requiretty" is for classic sudo set to require a tty (old EL). sudo-rs
# (Ubuntu 25.10 and later) has no such setting, never requires a tty, and
# rejects the whole file because of it: drop the line when visudo refuses.
write_sudoers yes
if ! visudo -cf "$tmp" >/dev/null 2>&1; then
	write_sudoers no
	if ! visudo -cf "$tmp" >/dev/null; then
		rm -f "$tmp"
		fail "visudo rejected the sudoers rule"
	fi
fi
mv -f "$tmp" "$sudoers"

install -o root -g root -m 0644 "$stage/proxy-sweep.service" "$unit"
systemctl daemon-reload
systemctl enable proxy-sweep.service >/dev/null 2>&1 || fail "could not enable proxy-sweep.service"
install -d -o root -g root -m 0700 /var/lib/proxy-guard

echo "PROXY-INSTALL-OK"
