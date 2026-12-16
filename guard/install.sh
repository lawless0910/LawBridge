#!/bin/sh
# Run as root, through sudo or doas, by the client's install command (spec
# 8.1):
#
#   sh install.sh STAGE USER SHA256
#
# STAGE holds proxy-guard and proxy-sweep.service as uploaded by the
# app; SHA256 is the checksum the app expects for proxy-guard. USER may
# then run "proxy-guard start|status|sweep" through sudo (or doas where
# there is no sudo) without a password, and nothing else. A boot hook
# sweeps what a session cut off by a reboot left behind: a systemd unit,
# an OpenRC service, or an @reboot cron line. The last line printed tells
# the app the result.
set -eu
umask 022
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
stage=$1 user=$2 want=$3
guard=/usr/local/sbin/proxy-guard
sudoers=/etc/sudoers.d/proxy-guard
doas_d=/etc/doas.d/proxy-guard.conf
doas_conf=/etc/doas.conf
unit=/etc/systemd/system/proxy-sweep.service
openrc=/etc/init.d/proxy-sweep
cron=/etc/cron.d/proxy-sweep

fail() {
	echo "PROXY-INSTALL-ERR $*"
	exit 1
}

[ "$(id -u)" = 0 ] || fail "not running as root"
case $user in '' | *[!a-z0-9_.-]* | [!a-z_]*) fail "unusable user name" ;; esac
case $want in *[!0-9a-f]*) fail "bad checksum" ;; esac
[ ${#want} = 64 ] || fail "bad checksum"
if command -v sudo >/dev/null 2>&1; then
	tool=sudo
	command -v visudo >/dev/null 2>&1 || fail "visudo not found"
elif command -v doas >/dev/null 2>&1; then
	tool=doas
else
	fail "neither sudo nor doas is installed"
fi
for c in flock awk sed sha256sum install mktemp; do
	command -v $c >/dev/null 2>&1 || fail "$c not found"
done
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

# The guard: check what landed before putting it in place.
install -d -o root -g root -m 0755 /usr/local/sbin
install -o root -g root -m 0755 "$stage/proxy-guard" "$guard.new"
got=$(sha256sum "$guard.new" | cut -d' ' -f1)
if [ "$got" != "$want" ]; then
	rm -f "$guard.new"
	fail "guard checksum mismatch after copying"
fi
mv -f "$guard.new" "$guard"

if [ $tool = sudo ]; then
	# sudoers: one line per user, checked by visudo before it is used.
	# Files whose name has a dot are ignored by sudo, so the temporary one
	# is inert.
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
else
	# doas: the same three commands, with no other arguments. The last
	# matching rule wins, so ours go at the end of doas.conf when there is
	# no doas.d folder (Alpine reads /etc/doas.d/*.conf).
	rules() { # existing-rules-file
		if [ -f "$1" ]; then
			grep -E "^permit nopass [a-z_][a-z0-9_.-]* as root cmd $guard args (start|status|sweep)\$" "$1" |
				grep -v "^permit nopass $user " || true
		fi
		for a in start status sweep; do
			echo "permit nopass $user as root cmd $guard args $a"
		done
	}
	if [ -d /etc/doas.d ]; then
		tmp=$(mktemp /etc/doas.d/.proxy.XXXXXX)
		rules "$doas_d" >"$tmp"
		chmod 0400 "$tmp"
		if ! doas -C "$tmp" >/dev/null 2>&1; then
			rm -f "$tmp"
			fail "doas rejected the rule"
		fi
		mv -f "$tmp" "$doas_d"
	else
		[ -f "$doas_conf" ] || install -o root -g root -m 0400 /dev/null "$doas_conf"
		tmp=$(mktemp /etc/.doas.proxy.XXXXXX)
		{
			awk '/^# BEGIN proxy-guard$/ { skip = 1; next } /^# END proxy-guard$/ { skip = 0; next } !skip' "$doas_conf"
			echo "# BEGIN proxy-guard"
			awk '/^# BEGIN proxy-guard$/ { on = 1; next } /^# END proxy-guard$/ { on = 0 } on' "$doas_conf" >"$tmp.old"
			rules "$tmp.old"
			rm -f "$tmp.old"
			echo "# END proxy-guard"
		} >"$tmp"
		chmod --reference="$doas_conf" "$tmp" 2>/dev/null || chmod 0400 "$tmp"
		if ! doas -C "$tmp" >/dev/null 2>&1; then
			rm -f "$tmp"
			fail "doas rejected the rule"
		fi
		mv -f "$tmp" "$doas_conf"
	fi
fi

# Boot sweep.
if [ $systemd = yes ]; then
	install -o root -g root -m 0644 "$stage/proxy-sweep.service" "$unit"
	systemctl daemon-reload
	systemctl enable proxy-sweep.service >/dev/null 2>&1 || fail "could not enable proxy-sweep.service"
elif command -v rc-update >/dev/null 2>&1 && [ -d /etc/init.d ]; then
	cat >"$openrc.new" <<EOF
#!/sbin/openrc-run
description="proxy-guard: remove what a session cut off by a reboot left behind"
depend() {
	need localmount
}
start() {
	ebegin "Sweeping proxy-guard leftovers"
	$guard sweep --boot >/dev/null
	eend \$?
}
EOF
	chmod 0755 "$openrc.new"
	mv -f "$openrc.new" "$openrc"
	rc-update add proxy-sweep default >/dev/null 2>&1 || fail "could not enable the proxy-sweep service"
elif [ -d /etc/cron.d ]; then
	echo "@reboot root $guard sweep --boot >/dev/null 2>&1" >"$cron.new"
	chmod 0644 "$cron.new"
	mv -f "$cron.new" "$cron"
else
	echo "NOTE no boot hook (no systemd, OpenRC or /etc/cron.d): leftovers of a reboot are swept when the next session starts"
fi
install -d -o root -g root -m 0700 /var/lib/proxy-guard

echo "PROXY-INSTALL-OK"
