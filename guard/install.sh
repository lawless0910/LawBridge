#!/bin/sh
# Run as root, through sudo, by `lawbridge install` (spec 8.1):
#
#   sh install.sh STAGE USER SHA256
#
# STAGE holds lawbridge-guard and lawbridge-sweep.service as uploaded by the
# app; SHA256 is the checksum the app expects for lawbridge-guard. USER may
# then run "lawbridge-guard start|status|sweep" through sudo without a
# password, and nothing else. The last line printed tells the app the result.
set -eu
umask 022
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
stage=$1 user=$2 want=$3
guard=/usr/local/sbin/lawbridge-guard
sudoers=/etc/sudoers.d/lawbridge
unit=/etc/systemd/system/lawbridge-sweep.service

fail() {
	echo "LAWBRIDGE-INSTALL-ERR $*"
	exit 1
}

[ "$(id -u)" = 0 ] || fail "not running as root"
case $user in '' | *[!a-z0-9_.-]* | [!a-z_]*) fail "unusable user name" ;; esac
case $want in *[!0-9a-f]*) fail "bad checksum" ;; esac
[ ${#want} = 64 ] || fail "bad checksum"
command -v visudo >/dev/null 2>&1 || fail "visudo not found"
command -v systemctl >/dev/null 2>&1 || fail "systemd is required"

# The guard: check what landed before putting it in place.
install -d -o root -g root -m 0755 /usr/local/sbin
install -o root -g root -m 0755 "$stage/lawbridge-guard" "$guard.new"
got=$(sha256sum "$guard.new" | cut -d' ' -f1)
if [ "$got" != "$want" ]; then
	rm -f "$guard.new"
	fail "guard checksum mismatch after copying"
fi
mv -f "$guard.new" "$guard"

# sudoers: one line per user, checked by visudo before it is used. Files
# whose name has a dot are ignored by sudo, so the temporary one is inert.
tmp=$(mktemp /etc/sudoers.d/.lawbridge.XXXXXX)
write_sudoers() { # with-requiretty: yes|no
	{
		if [ "$1" = yes ]; then
			echo 'Defaults!/usr/local/sbin/lawbridge-guard !requiretty'
		fi
		if [ -f "$sudoers" ]; then
			grep -E '^[a-z_][a-z0-9_.-]* ALL=\(root\) NOPASSWD: /usr/local/sbin/lawbridge-guard start, ' "$sudoers" |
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

install -o root -g root -m 0644 "$stage/lawbridge-sweep.service" "$unit"
systemctl daemon-reload
systemctl enable lawbridge-sweep.service >/dev/null 2>&1 || fail "could not enable lawbridge-sweep.service"
install -d -o root -g root -m 0700 /var/lib/lawbridge

echo "LAWBRIDGE-INSTALL-OK"
