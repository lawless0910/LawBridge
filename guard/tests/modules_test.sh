#!/bin/sh
# Tests the guard's file editing for the dnf, yum and podman modules (spec
# 8.5, 8.6): marked blocks in INI files, repo host discovery, removing a
# block from a file without a final line end, and the forward check.
# Needs only a POSIX sh and awk:
#   sh guard/tests/modules_test.sh
set -u
here=$(cd "$(dirname "$0")" && pwd)
set -- __lib
# shellcheck source=../proxy-guard
. "$here/../proxy-guard"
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
	if [ "$2" = "$3" ]; then ok "$1"; else fail "$1" "got:" "$2" "want:" "$3"; fi
}

sid=0123456789abcdef
body='proxy=http://127.0.0.1:34567
proxy_username=proxy
proxy_password=AbCdEfGhIjKlMnOpQrStUvWxYz012345
'

dnf='# dnf.conf
[main]
gpgcheck=1
installonly_limit=3'
got=$(printf '%s\n' "$dnf" | ini_add_block "$sid" main "$body")
same "block goes right after [main]" "$got" "# dnf.conf
[main]
# BEGIN proxy-guard $sid
proxy=http://127.0.0.1:34567
proxy_username=proxy
proxy_password=AbCdEfGhIjKlMnOpQrStUvWxYz012345
# END proxy-guard $sid
gpgcheck=1
installonly_limit=3"
same "removing it gives the file back" "$(printf '%s\n' "$got" | ini_del_block "$sid")" "$dnf"
same "another session's block stays" "$(printf '%s\n' "$got" | ini_del_block fedcba9876543210)" "$got"

got=$(printf '[other]\na=1\n' | ini_add_block "$sid" main "$body")
same "a file without [main] gets one inside the block" "$got" "[other]
a=1
# BEGIN proxy-guard $sid
[main]
proxy=http://127.0.0.1:34567
proxy_username=proxy
proxy_password=AbCdEfGhIjKlMnOpQrStUvWxYz012345
# END proxy-guard $sid"
same "...and loses it again" "$(printf '%s\n' "$got" | ini_del_block "$sid")" "[other]
a=1"

got=$(printf '%s\n' "  [base]
baseurl=https://example.org/
[internal]
baseurl=http://repo/
[updates]
baseurl=https://example.org/u
[internal]
x=1" | ini_add_block "$sid" "base internal" 'proxy=
')
same "repo sections, headers with spaces, first of a repeated name" "$got" "  [base]
# BEGIN proxy-guard $sid
proxy=
# END proxy-guard $sid
baseurl=https://example.org/
[internal]
# BEGIN proxy-guard $sid
proxy=
# END proxy-guard $sid
baseurl=http://repo/
[updates]
baseurl=https://example.org/u
[internal]
x=1"

same "backslashes in the body stay as they are" "$(printf '[main]\n' | ini_add_block "$sid" main 'a=\t\n\\
' | sed -n 3p)" 'a=\t\n\\'

printf '[main]\n# BEGIN proxy-guard %s\nproxy=x\n' "$sid" >"$tmp/open"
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
[ -L "$tmp/repos/link.repo" ] || rm -f "$tmp/repos/link.repo"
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

# apk repositories and zypper repos feed no_proxy.
printf '%s\n' '#http://old.lan/alpine' 'https://dl-cdn.alpinelinux.org/alpine/v3.20/main' 'http://10.0.0.5/alpine/v3.20/community' >"$tmp/repositories"
APK_REPOS=$tmp/repositories ZYPP_REPO_DIR=$tmp/repos WANT='shell apk'
same "apk repository hosts, comments skipped" "$(env_repo_hosts)" "dl-cdn.alpinelinux.org
10.0.0.5"
WANT='shell zypper'
same "zypper repo hosts" "$(env_repo_hosts | sort -u | tr '\n' ' ')" "10.1.2.3 mirror.example.com mirrors.fedoraproject.org mirrors.rockylinux.org repo.lan "

# block_remove puts back a file that had no final line end.
SID=$sid
printf '[main]\ngpgcheck=1' >"$tmp/noeol.conf"
orig=$(sha_of "$tmp/noeol.conf")
ini_add_block "$sid" main "$body" <"$tmp/noeol.conf" >"$tmp/noeol.new"
mv "$tmp/noeol.new" "$tmp/noeol.conf"
block_remove dnf "$sid" "$tmp/noeol.conf" "$orig" 2>/dev/null
same "a file without a final line end comes back byte for byte" "$(sha_of "$tmp/noeol.conf")" "$orig"

# EL7 has nft 0.8: it cannot read rules from stdin, and iptables is preferred.
nft() { echo "$NFT_VERSION"; }
NFT_VERSION="nftables v0.8 (Joe Btfsplk)"
nft_recent; same "nft 0.8 is old" "$?" 1
NFT_VERSION="nftables v0.9.3 (Topsy)"
nft_recent; same "nft 0.9.3 is recent" "$?" 0
NFT_VERSION="nftables v1.0.9 (Old Doc Yak #3)"
nft_recent; same "nft 1.0.9 is recent" "$?" 0
unset -f nft

# Values that must not be read as octal or break arithmetic.
same "dec strips leading zeros" "$(dec 00090) $(dec 0) $(dec 000)" "90 0 0"

echo
echo "$fails failed"
[ "$fails" = 0 ]
