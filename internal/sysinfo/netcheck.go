package sysinfo

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// Network checks run from the server: what the server itself sees when it
// pings, resolves, connects or fetches. Each check is a small sh script
// with fallbacks for the commands a minimal or BusyBox system may lack;
// it prints for people, and exits 0 when the check passed.

// Check kinds.
const (
	CheckPing   = "ping"
	CheckDNS    = "dns"
	CheckTCP    = "tcp"
	CheckHTTP   = "http"
	CheckTrace  = "trace"
	CheckRoute  = "route"
	CheckListen = "listen"
)

// NetCheck is one check to run.
type NetCheck struct {
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"` // host name or IP
	Ports  string `json:"ports,omitempty"`  // tcp: "22", "80,443", "8000-8010"
	URL    string `json:"url,omitempty"`    // http
}

// MaxCheckPorts is the most ports one TCP check tries.
const MaxCheckPorts = 32

var (
	hostRE = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9_.-]{0,252})$`)
	urlRE  = regexp.MustCompile(`^https?://[A-Za-z0-9\[]` + "[!-~]*$") // printable ASCII, no spaces
)

// CheckHost validates a host name or an IP address for a check.
func CheckHost(s string) error {
	s = strings.TrimSpace(s)
	if ip := net.ParseIP(strings.Trim(s, "[]")); ip != nil {
		return nil
	}
	if !hostRE.MatchString(s) || strings.Contains(s, "..") {
		return fmt.Errorf("tên máy hoặc IP không hợp lệ: %q", s)
	}
	return nil
}

// ParsePorts reads "22", "80,443" or "8000-8010" (mixed, at most
// MaxCheckPorts ports).
func ParsePorts(s string) ([]int, error) {
	var out []int
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		lo, hi, isRange := strings.Cut(f, "-")
		a, err1 := strconv.Atoi(strings.TrimSpace(lo))
		b := a
		var err2 error
		if isRange {
			b, err2 = strconv.Atoi(strings.TrimSpace(hi))
		}
		if err1 != nil || err2 != nil || a < 1 || b > 65535 || b < a {
			return nil, fmt.Errorf("cổng không hợp lệ: %q", f)
		}
		for p := a; p <= b; p++ {
			if len(out) == MaxCheckPorts {
				return nil, fmt.Errorf("tối đa %d cổng mỗi lần", MaxCheckPorts)
			}
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("chưa nhập cổng")
	}
	return out, nil
}

// checkHead starts every check: sbin on the path, and say for headings.
const checkHead = `PATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin
say() { printf '\n== %s\n' "$*"; }
has() { command -v "$1" >/dev/null 2>&1; }
`

// NetCheckScript returns the script for c.
func NetCheckScript(c NetCheck) (string, error) {
	t := strings.Trim(strings.TrimSpace(c.Target), "[]")
	needHost := c.Kind == CheckPing || c.Kind == CheckDNS || c.Kind == CheckTCP || c.Kind == CheckTrace
	if needHost || (c.Kind == CheckRoute && t != "") {
		if t == "" {
			return "", errors.New("chưa nhập tên máy hoặc IP")
		}
		if err := CheckHost(t); err != nil {
			return "", err
		}
	}
	s := checkHead + "t=" + shq(t) + "\n"
	switch c.Kind {
	case CheckPing:
		s += pingScript
	case CheckDNS:
		s += dnsScript
	case CheckTCP:
		ports, err := ParsePorts(c.Ports)
		if err != nil {
			return "", err
		}
		ps := make([]string, len(ports))
		for i, p := range ports {
			ps[i] = strconv.Itoa(p)
		}
		s += "ports='" + strings.Join(ps, " ") + "'\n" + tcpScript
	case CheckHTTP:
		u := strings.TrimSpace(c.URL)
		if u != "" && !strings.Contains(u, "://") {
			u = "https://" + u
		}
		if len(u) > 2000 || !urlRE.MatchString(u) {
			return "", errors.New("URL không hợp lệ (cần dạng http://… hoặc https://…, không có dấu cách)")
		}
		s += "u=" + shq(u) + "\n" + httpScript
	case CheckTrace:
		s += traceScript
	case CheckRoute:
		s += routeScript
	case CheckListen:
		s += listenScript
	default:
		return "", fmt.Errorf("không biết kiểu kiểm tra %q", c.Kind)
	}
	return s, nil
}

const pingScript = `if ! has ping; then echo "Server không có lệnh ping (gói iputils-ping hoặc iputils)."; exit 127; fi
say "ping $t"
ping -c 4 -W 2 "$t"; rc=$?
if [ $rc != 0 ]; then
  case $t in *:*) if has ping6; then say "ping6 $t"; ping6 -c 4 "$t"; rc=$?; fi;; esac
fi
[ $rc = 0 ] || echo "
Không ping được. ICMP có thể bị firewall chặn dù máy vẫn chạy: thử kiểm tra cổng TCP."
exit $rc
`

const dnsScript = `say "Máy chủ DNS server đang dùng (/etc/resolv.conf)"
grep -E '^[[:space:]]*(nameserver|search|domain|options)' /etc/resolv.conf 2>/dev/null || echo "(không đọc được /etc/resolv.conf)"
if has resolvectl && resolvectl status >/dev/null 2>&1; then
  say "systemd-resolved"
  resolvectl status 2>/dev/null | grep -E 'Current DNS|DNS Servers|DNS Domain' | sed 's/^ *//' | sort -u
fi
rc=1
if has getent; then
  say "getent ahosts $t (như các chương trình trên server thấy)"
  getent ahosts "$t" | awk '{print $1, $2}' | sort -u && [ -n "$(getent ahosts "$t")" ] && rc=0
fi
if printf '%s' "$t" | grep -Eq '^[0-9.]+$|:'; then
  if has dig; then say "dig -x $t"; dig +noall +answer -x "$t" && rc=0
  elif has host; then say "host $t"; host "$t" && rc=0
  elif has nslookup; then say "nslookup $t"; nslookup "$t" && rc=0; fi
else
  if has dig; then say "dig $t"; dig +noall +answer "$t" A "$t" AAAA && rc=0
  elif has host; then say "host $t"; host "$t" && rc=0
  elif has nslookup; then say "nslookup $t"; nslookup "$t" && rc=0; fi
fi
[ $rc = 0 ] || echo "
Không phân giải được $t."
exit $rc
`

// tcpScript tries each port with bash's /dev/tcp, else nc, else curl,
// 5 seconds each.
const tcpScript = `how=
if has bash && has timeout; then how=bash; elif has nc; then how=nc; elif has curl; then how=curl; fi
if [ -z "$how" ]; then echo "Server không có bash, nc hay curl để thử kết nối."; exit 127; fi
say "Kết nối TCP tới $t (thử bằng $how, chờ tối đa 5 giây mỗi cổng)"
bad=0
for p in $ports; do
  case $how in
  bash) out=$(timeout 5 bash -c 'exec 3<>"/dev/tcp/$0/$1"' "$t" "$p" 2>&1); rc=$?;;
  nc) s0=$(date +%s); out=$(nc -z -w 5 "$t" "$p" 2>&1); rc=$?; [ $rc != 0 ] && [ $(($(date +%s) - s0)) -ge 4 ] && rc=124;;
  curl)
    case $t in *:*) h="[$t]";; *) h=$t;; esac
    out=$(curl -sv --connect-timeout 5 -m 2 "telnet://$h:$p" </dev/null 2>&1)
    if printf '%s' "$out" | grep -q 'Connected to'; then rc=0; elif printf '%s' "$out" | grep -qi 'timed out'; then rc=124; else rc=1; fi
    out=$(printf '%s' "$out" | grep -iE 'refused|resolve|unreachable' | head -n1);;
  esac
  out=$(printf '%s' "$out" | sed 's/^.*: //' | head -n1)
  case $rc in
  0) echo "cổng $p: MỞ (kết nối được)";;
  124|143) echo "cổng $p: KHÔNG TRẢ LỜI sau 5 giây (thường là firewall chặn, hoặc máy không tồn tại)"; bad=1;;
  *) echo "cổng $p: ĐÓNG${out:+ ($out)}"; bad=1;;
  esac
done
exit $bad
`

const httpScript = `if has curl; then
  say "curl $u"
  curl -sS -o /dev/null -L --max-redirs 5 -m 30 -w 'Mã HTTP: %{http_code}\nURL cuối cùng: %{url_effective}\nIP máy chủ: %{remote_ip} cổng %{remote_port}\nThời gian: DNS %{time_namelookup}s, kết nối %{time_connect}s, TLS %{time_appconnect}s, byte đầu %{time_starttransfer}s, tổng %{time_total}s\nĐã tải: %{size_download} byte (%{speed_download} byte/giây)\n' "$u"; rc=$?
  if [ $rc = 0 ]; then
    say "Header trả về"
    curl -sS -I -L --max-redirs 5 -m 30 "$u" 2>&1 | tr -d '\r' | head -n 60
  fi
elif has wget; then
  say "wget $u"
  out=$(wget -S --spider -T 30 "$u" 2>&1); rc=$?
  printf '%s\n' "$out" | head -n 60
else
  echo "Server không có curl hay wget (cài gói curl)."; exit 127
fi
case $u in
https://*)
  if has openssl; then
    h=${u#https://}; h=${h%%/*}; h=${h%%\?*}; h=${h##*@}
    case $h in
    \[*\]:*) sn=${h%:*}; hp=$h;;
    \[*\]) sn=$h; hp=$h:443;;
    *:*) sn=${h%:*}; hp=$h;;
    *) sn=$h; hp=$h:443;;
    esac
    sn=${sn#[}; sn=${sn%]}
    say "Chứng chỉ TLS của $hp"
    c=$(echo | { if has timeout; then timeout 15 openssl s_client -servername "$sn" -connect "$hp"; else openssl s_client -servername "$sn" -connect "$hp"; fi; } 2>/dev/null)
    if [ -n "$c" ]; then
      printf '%s\n' "$c" | openssl x509 -noout -subject -issuer -dates 2>/dev/null
      printf '%s\n' "$c" | openssl x509 -noout -ext subjectAltName 2>/dev/null | tail -n +2 | sed 's/^ */Tên: /'
      printf '%s\n' "$c" | openssl x509 -noout -checkend 1209600 >/dev/null 2>&1 || echo "CẢNH BÁO: chứng chỉ hết hạn trong vòng 14 ngày (hoặc đã hết hạn)."
      printf '%s\n' "$c" | grep -E 'Verify return code' | sed 's/^ *//'
    else
      echo "Không lấy được chứng chỉ."
    fi
  fi;;
esac
exit $rc
`

const traceScript = `if has traceroute; then
  say "traceroute $t (tối đa 20 chặng)"
  traceroute -n -w 2 -q 1 -m 20 "$t"
elif has tracepath; then
  say "tracepath $t"
  tracepath -n -m 20 "$t" 2>/dev/null || tracepath -n "$t"
elif has mtr; then
  say "mtr $t"
  mtr -n -r -c 1 "$t"
else
  echo "Server không có traceroute, tracepath hay mtr (gói traceroute hoặc iputils-tracepath)."; exit 127
fi
`

const routeScript = `if [ -n "$t" ]; then
  a=$t
  case $t in
  *[!0-9.:a-fA-F]*) if has getent; then a=$(getent ahosts "$t" | awk 'NR==1{print $1}'); fi;;
  esac
  say "Đường đi tới $t${a:+ ($a)}"
  if [ -z "$a" ]; then echo "Không phân giải được $t."
  elif has ip; then ip route get "$a"
  else echo "(server không có lệnh ip: gói iproute2)"; fi
fi
say "Bảng định tuyến IPv4"
if has ip; then ip -4 route show; elif has route; then route -n; elif has netstat; then netstat -rn; else echo "(server không có ip, route hay netstat: gói iproute2)"; fi
if has ip && [ -n "$(ip -6 route show 2>/dev/null | grep -v '^fe80\|^unreachable\|^multicast\|^ff00')" ]; then
  say "Bảng định tuyến IPv6"
  ip -6 route show | grep -v '^fe80\|^unreachable\|^multicast\|^ff00'
fi
if has ip && [ "$(ip rule show 2>/dev/null | wc -l)" -gt 3 ]; then
  say "Policy routing (ip rule)"
  ip rule show
fi
`

const listenScript = `say "Cổng đang mở chờ kết nối trên server"
if has ss; then ss -tulnp 2>/dev/null || ss -tuln
elif has netstat; then netstat -tulnp 2>/dev/null || netstat -tuln
else echo "Server không có ss hay netstat (gói iproute2 hoặc net-tools)."; exit 127; fi
[ "$(id -u)" = 0 ] || echo "
(Chạy bằng sudo để thấy tên tiến trình của mọi cổng.)"
`
