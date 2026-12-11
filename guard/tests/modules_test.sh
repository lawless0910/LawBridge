#!/bin/bash
# Tests the guard's file editing for the dnf, yum and podman modules (spec
# 8.5, 8.6): marked blocks in INI files and repo host discovery. Needs only
# bash and awk:
#   bash guard/tests/modules_test.sh
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=../lawbridge-guard
source "$here/../lawbridge-guard"
set +e

fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

ok() { echo "ok    $1"; }
fail() {
	echo "FAIL  $1"
	shift
	printf '      %s\n' "$@"
	fails=$((fails + 1))
}
# same NAME GOT WANT
same() {
	if [[ $2 == "$3" ]]; then ok "$1"; else fail "$1" "got:" "$2" "want:" "$3"; fi
}

sid=0123456789abcdef
body='proxy=http://127.0.0.1:34567
proxy_username=lawbridge
proxy_password=AbCdEfGhIjKlMnOpQrStUvWxYz012345
'

dnf='# dnf.conf
[main]
gpgcheck=1
installonly_limit=3
'
got=$(ini_add_block "$sid" main "$body" <<<"$dnf")
same "block goes right after [main]" "$got" "# dnf.conf
[main]
# BEGIN lawbridge $sid
proxy=http://127.0.0.1:34567
proxy_username=lawbridge
proxy_password=AbCdEfGhIjKlMnOpQrStUvWxYz012345
# END lawbridge $sid
gpgcheck=1
installonly_limit=3"
same "removing it gives the file back" "$(ini_del_block "$sid" <<<"$got")" "${dnf%$'\n'}"
same "another session's block stays" "$(ini_del_block fedcba9876543210 <<<"$got")" "$got"

got=$(ini_add_block "$sid" main "$body" <<<"[other]
a=1")
same "a file without [main] gets one inside the block" "$got" "[other]
a=1
# BEGIN lawbridge $sid
[main]
proxy=http://127.0.0.1:34567
proxy_username=lawbridge
proxy_password=AbCdEfGhIjKlMnOpQrStUvWxYz012345
# END lawbridge $sid"
same "...and loses it again" "$(ini_del_block "$sid" <<<"$got")" "[other]
a=1"

got=$(ini_add_block "$sid" "base internal" 'proxy=
' <<<"  [base]
baseurl=https://example.org/
[internal]
baseurl=http://repo/
[updates]
baseurl=https://example.org/u
[internal]
x=1")
same "repo sections, headers with spaces, first of a repeated name" "$got" "  [base]
# BEGIN lawbridge $sid
proxy=
# END lawbridge $sid
baseurl=https://example.org/
[internal]
# BEGIN lawbridge $sid
proxy=
# END lawbridge $sid
baseurl=http://repo/
[updates]
baseurl=https://example.org/u
[internal]
x=1"

same "backslashes in the body stay as they are" "$(ini_add_block "$sid" main 'a=\t\n\\
' <<<'[main]' | sed -n 3p)" 'a=\t\n\\'

printf '[main]\n# BEGIN lawbridge %s\nproxy=x\n' "$sid" >"$tmp/open"
if ini_del_block "$sid" <"$tmp/open" >/dev/null; then
	fail "a block without its END line is refused"
else
	ok "a block without its END line is refused"
fi

printf '%s' '[main]
gpgcheck=1
#proxy=http://old:3128
[repo]
proxy=http://r:3128
' >"$tmp/conf"
has() { # name want(0|1) section keys
	ini_has_key "$tmp/conf" "$3" "$4"
	same "$1" "$?" "$2"
}
has "a commented-out proxy does not count" 1 main 'proxy|proxy_username|proxy_password|proxy_auth_method'
has "another section's proxy does not count" 1 main proxy
has "the repo's own proxy counts" 0 repo proxy
has "keys are matched whole" 1 main 'gpg'
printf '[main]\nproxy_username = me\n' >"$tmp/conf"
has "proxy_username counts, spaces around =" 0 main 'proxy|proxy_username|proxy_password|proxy_auth_method'

mkdir "$tmp/repos"
cat >"$tmp/repos/a.repo" <<'EOF'
[baseos]
name=BaseOS
mirrorlist=https://mirrors.rockylinux.org/mirrorlist?arch=$basearch&repo=BaseOS-$releasever
#baseurl=http://dl.rockylinux.org/$contentdir/$releasever/BaseOS/$basearch/os/
[local]
baseurl=http://repo.lan:8080/el9/
        https://user:pw@10.1.2.3/el9/
        ftp://mirror.example.com/el9/
enabled=1
[meta]
metalink=https://mirrors.fedoraproject.org/metalink?repo=epel-9
EOF
printf '[x]\nbaseurl=file:///srv/repo\n' >"$tmp/repos/b.repo"
ln -s "$tmp/repos/a.repo" "$tmp/repos/link.repo" 2>/dev/null
# Git Bash copies instead of linking unless told otherwise.
[[ -L $tmp/repos/link.repo ]] || rm -f "$tmp/repos/link.repo"
got=$(repo_section_hosts "$tmp/repos" | sed "s#$tmp/repos/##")
same "repo hosts: mirrorlist, multi-line baseurl, metalink; no comments, files or links" "$got" "a.repo	baseos	mirrors.rockylinux.org
a.repo	local	repo.lan
a.repo	local	10.1.2.3
a.repo	local	mirror.example.com
a.repo	meta	mirrors.fedoraproject.org"

same "internal hosts (no DNS needed)" "$(printf '%s\n' repo 10.1.2.3 192.168.1.5 172.20.0.1 'bad host' | internal_hosts | sort)" "10.1.2.3
172.20.0.1
192.168.1.5
repo"

echo
echo "$fails failed"
((fails == 0))
