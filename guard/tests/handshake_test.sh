#!/bin/bash
# Tests the guard's handshake parser (spec 8.3 and 14.4). Needs only bash:
#   bash guard/tests/handshake_test.sh
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=../lawbridge-guard
source "$here/../lawbridge-guard"
set +e

fails=0
check() { # name expected-rc expected-output-pattern input
	local name=$1 want_rc=$2 pattern=$3 input=$4 out rc
	out=$( (read_handshake && declare -p HS) <<<"$input" 2>&1)
	rc=$?
	if [[ $rc == "$want_rc" && $out =~ $pattern ]]; then
		echo "ok    $name"
	else
		echo "FAIL  $name (rc=$rc): ${out:0:200}"
		fails=$((fails + 1))
	fi
}

good='v=1
session=0123456789abcdef
port=34567
token=AbCdEfGhIjKlMnOpQrStUvWxYz012345
ttl=28800
apply=shell,apt
restart_ok=0
client=192.168.220.1'

check "valid handshake" 0 'token.*AbCdEf' "$good
go"
check "valid with no_proxy_extra" 0 'no_proxy_extra.*=\"10.0.0.0/8,repo.lan\"' "$good
no_proxy_extra=10.0.0.0/8,repo.lan
go"
check "valid IPv6 client" 0 'client.*fd00::1' "${good/client=192.168.220.1/client=fd00::1}
go"
check "empty apply (firewall only)" 0 'apply.*=\"\"' "${good/apply=shell,apt/apply=}
go"

bad() { check "$1" 1 '^ERR bad_handshake' "$2"; }
bad "port=1;id" "${good/port=34567/port=1;id}
go"
bad "apply=shell;id" "${good/apply=shell,apt/apply=shell;id}
go"
bad "10KB line" "$good
no_proxy_extra=$(printf 'a%.0s' {1..10240})
go"
bad "line over 1024 bytes" "$good
x=$(printf 'a%.0s' {1..1030})
go"
bad "unknown key" "$good
evil=1
go"
bad "repeated key" "$good
port=34568
go"
bad "missing key" "${good/restart_ok=0
/}
go"
bad "no go line (EOF)" "$good"
bad "version 2" "${good/v=1/v=2}
go"
bad "short token" "${good/token=AbCdEfGhIjKlMnOpQrStUvWxYz012345/token=abc}
go"
bad "token with symbol" "${good/token=AbCdEfGhIjKlMnOpQrStUvWxYz012345/token=AbCdEfGhIjKlMnOpQrStUvWxYz01234\$}
go"
bad "port below range" "${good/port=34567/port=19999}
go"
bad "port above range" "${good/port=34567/port=61000}
go"
bad "ttl too small" "${good/ttl=28800/ttl=59}
go"
bad "ttl too big" "${good/ttl=28800/ttl=86401}
go"
bad "uppercase session" "${good/session=0123456789abcdef/session=0123456789ABCDEF}
go"
bad "unknown module" "${good/apply=shell,apt/apply=shell,evil}
go"
bad "repeated module" "${good/apply=shell,apt/apply=apt,apt}
go"
bad "client with command" "${good/client=192.168.220.1/client=\$(id)}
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
bad "CRLF line ends" "$(printf '%s\r\n' "$good" go)"
bad "restart_ok=2" "${good/restart_ok=0/restart_ok=2}
go"

# The handshake start saves for the session: checked again, removed once read.
check_stash() { # name expected-rc expected-output-pattern content
	local name=$1 want_rc=$2 pattern=$3 f out rc
	f=$(mktemp)
	printf '%s\n' "$4" >"$f"
	out=$( (load_stash "$f" && declare -p HS) 2>&1)
	rc=$?
	if [[ $rc == "$want_rc" && $out =~ $pattern && ! -e $f ]]; then
		echo "ok    stash: $name"
	else
		echo "FAIL  stash: $name (rc=$rc, file left: $([[ -e $f ]] && echo yes || echo no)): ${out:0:200}"
		fails=$((fails + 1))
	fi
	rm -f -- "$f"
}

stash="${good#v=1
}
no_proxy_extra=
sudo_uid=1000
sudo_user=lawless"

check_stash "valid" 0 'sudo_uid.*=\"1000\"' "$stash"
check_stash "valid, empty no_proxy_extra" 0 'no_proxy_extra.*=\"\"' "${stash/no_proxy_extra=
/}"
check_stash "bad token" 1 '^$' "${stash/token=AbCdEfGhIjKlMnOpQrStUvWxYz012345/token=x;id}"
check_stash "bad sudo_uid" 1 '^$' "${stash/sudo_uid=1000/sudo_uid=1000;id}"
check_stash "bad sudo_user" 1 '^$' "${stash/sudo_user=lawless/sudo_user=a b}"
check_stash "missing sudo_user" 1 '^$' "${stash/
sudo_user=lawless/}"
check_stash "missing token" 1 '^$' "${stash/token=AbCdEfGhIjKlMnOpQrStUvWxYz012345
/}"

echo "$fails failed"
exit $((fails > 0))
