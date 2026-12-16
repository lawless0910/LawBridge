#!/bin/sh
# Tests the guard's handshake parser (spec 8.3 and 14.4). Needs only a
# POSIX sh (dash, BusyBox ash, bash):
#   sh guard/tests/handshake_test.sh
set -u
here=$(cd "$(dirname "$0")" && pwd)
set -- __lib
# shellcheck source=../proxy-guard
. "$here/../proxy-guard"
set +e

fails=0
dump() {
	printf 'session=%s port=%s token=%s ttl=%s apply="%s" restart_ok=%s client=%s no_proxy_extra="%s" sudo_uid=%s sudo_user=%s\n' \
		"$HS_session" "$HS_port" "$HS_token" "$HS_ttl" "$HS_apply" "$HS_restart_ok" \
		"$HS_client" "$HS_no_proxy_extra" "$HS_sudo_uid" "$HS_sudo_user"
}
# check NAME EXPECTED_RC EXPECTED_OUTPUT_ERE INPUT
check() {
	out=$(printf '%s\n' "$4" | (read_handshake && dump) 2>&1)
	rc=$?
	if [ "$rc" = "$2" ] && printf '%s\n' "$out" | grep -E -q -e "$3"; then
		echo "ok    $1"
	else
		echo "FAIL  $1 (rc=$rc): $(printf '%s' "$out" | head -c 200)"
		fails=$((fails + 1))
	fi
}
# sub TEXT OLD NEW: TEXT with the first OLD replaced by NEW.
sub() {
	case $1 in
	*"$2"*) printf '%s%s%s' "${1%%"$2"*}" "$3" "${1#*"$2"}" ;;
	*) printf '%s' "$1" ;;
	esac
}
repeat() { # CHAR N
	awk -v c="$1" -v n="$2" 'BEGIN { s = ""; for (i = 0; i < n; i++) s = s c; print s }'
}

good='v=1
session=0123456789abcdef
port=34567
token=AbCdEfGhIjKlMnOpQrStUvWxYz012345
ttl=28800
apply=shell,apt
restart_ok=0
client=192.168.220.1'

check "valid handshake" 0 'token=AbCdEf' "$good
go"
check "valid with no_proxy_extra" 0 'no_proxy_extra="10.0.0.0/8,repo.lan"' "$good
no_proxy_extra=10.0.0.0/8,repo.lan
go"
check "valid IPv6 client" 0 'client=fd00::1 ' "$(sub "$good" client=192.168.220.1 client=fd00::1)
go"
check "empty apply (firewall only)" 0 'apply=""' "$(sub "$good" apply=shell,apt apply=)
go"
check "every module" 0 'apply="shell,apt,dnf,yum,zypper,apk,podman,docker,containerd"' "$(sub "$good" apply=shell,apt apply=shell,apt,dnf,yum,zypper,apk,podman,docker,containerd)
go"
check "port with leading zero is not octal" 1 '^ERR bad_handshake invalid port' "$(sub "$good" port=34567 port=09999)
go"

bad() { check "$1" 1 '^ERR bad_handshake' "$2"; }
bad "port=1;id" "$(sub "$good" port=34567 'port=1;id')
go"
bad "apply=shell;id" "$(sub "$good" apply=shell,apt 'apply=shell;id')
go"
bad "10KB line" "$good
no_proxy_extra=$(repeat a 10240)
go"
bad "line over 1024 bytes" "$good
x=$(repeat a 1030)
go"
bad "unknown key" "$good
evil=1
go"
bad "repeated key" "$good
port=34568
go"
bad "missing key" "$(sub "$good" 'restart_ok=0
' '')
go"
bad "no go line (EOF)" "$good"
bad "version 2" "$(sub "$good" v=1 v=2)
go"
bad "short token" "$(sub "$good" token=AbCdEfGhIjKlMnOpQrStUvWxYz012345 token=abc)
go"
bad "token with symbol" "$(sub "$good" token=AbCdEfGhIjKlMnOpQrStUvWxYz012345 'token=AbCdEfGhIjKlMnOpQrStUvWxYz01234$')
go"
bad "port below range" "$(sub "$good" port=34567 port=19999)
go"
bad "port above range" "$(sub "$good" port=34567 port=61000)
go"
bad "ttl too small" "$(sub "$good" ttl=28800 ttl=59)
go"
bad "ttl too big" "$(sub "$good" ttl=28800 ttl=86401)
go"
bad "uppercase session" "$(sub "$good" session=0123456789abcdef session=0123456789ABCDEF)
go"
bad "unknown module" "$(sub "$good" apply=shell,apt apply=shell,evil)
go"
bad "repeated module" "$(sub "$good" apply=shell,apt apply=apt,apt)
go"
bad "empty module" "$(sub "$good" apply=shell,apt apply=shell,,apt)
go"
bad "client with command" "$(sub "$good" client=192.168.220.1 'client=$(id)')
go"
bad "no_proxy_extra with space" "$good
no_proxy_extra=a b
go"
bad "no_proxy_extra with quote" "$good
no_proxy_extra=a'b
go"
bad "line without =" "$good
hello
go"
# Git Bash on Windows drops CRs on its own; no Linux shell does.
if case $(uname -s) in MINGW* | MSYS* | CYGWIN*) false ;; esac; then
	bad "CRLF line ends" "$(printf '%s\r\n' "$good" go)"
else
	echo 'skip  CRLF line ends (Windows shell)'
fi
bad "restart_ok=2" "$(sub "$good" restart_ok=0 restart_ok=2)
go"
bad "too many lines" "$(repeat 'x=1
' 40)go"

# The handshake start saves for the session: checked again, removed once read.
check_stash() { # name expected-rc expected-output-ERE content
	f=$(mktemp)
	printf '%s\n' "$4" >"$f"
	out=$( (load_stash "$f" && dump) 2>&1)
	rc=$?
	if [ "$rc" = "$2" ] && printf '%s\n' "$out" | grep -E -q -e "$3" && [ ! -e "$f" ]; then
		echo "ok    stash: $1"
	else
		left=no
		[ -e "$f" ] && left=yes
		echo "FAIL  stash: $1 (rc=$rc, file left: $left): $(printf '%s' "$out" | head -c 200)"
		fails=$((fails + 1))
	fi
	rm -f -- "$f"
}

stash="${good#v=1
}
no_proxy_extra=
sudo_uid=1000
sudo_user=lawless"

check_stash "valid" 0 'sudo_uid=1000 ' "$stash"
check_stash "valid, empty no_proxy_extra" 0 'no_proxy_extra=""' "$(sub "$stash" 'no_proxy_extra=
' '')"
check_stash "bad token" 1 '^$' "$(sub "$stash" token=AbCdEfGhIjKlMnOpQrStUvWxYz012345 'token=x;id')"
check_stash "bad sudo_uid" 1 '^$' "$(sub "$stash" sudo_uid=1000 'sudo_uid=1000;id')"
check_stash "bad sudo_user" 1 '^$' "$(sub "$stash" sudo_user=lawless 'sudo_user=a b')"
check_stash "missing sudo_user" 1 '^$' "$(sub "$stash" '
sudo_user=lawless' '')"
check_stash "missing token" 1 '^$' "$(sub "$stash" 'token=AbCdEfGhIjKlMnOpQrStUvWxYz012345
' '')"

echo "$fails failed"
[ "$fails" = 0 ]
