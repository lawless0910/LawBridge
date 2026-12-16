# LawBridge — dùng máy chạy app làm cổng internet tạm thời cho server Linux qua SSH

> Spec v0.1 — 2026-12-10. Binary: `lawbridge`.

---

## 0. Dành cho agent build app (đọc trước)

- Làm theo milestone ở mục 13. Xong milestone nào thì chạy test của milestone đó rồi mới sang milestone tiếp theo.
- **PHẢI** = bắt buộc. **NÊN** = khuyến nghị, được lùi sang milestone sau nhưng phải ghi lại trong `docs/TODO.md`.
- Mục 10 (bảo mật) không được cắt bớt để "cho nhanh". Nếu một yêu cầu bảo mật không đáp ứng được trên một distro, guard phải **từ chối apply module đó và báo rõ**, không âm thầm bỏ qua.
- Mục 15 liệt kê các điểm kỹ thuật chưa chắc chắn: kiểm chứng trên VM/máy thật trước khi dựa vào, và luôn viết đường fallback.
- Spec mơ hồ hoặc mâu thuẫn ở đâu thì hỏi lại người dùng, không tự đoán.

---

## 1. Bài toán

Server Linux nằm trong mạng nội bộ/offline, không ra được internet (ví dụ cụm Ceph, Proxmox, OpenStack). Kỹ sư có laptop có internet và SSH được vào server.

Yêu cầu:

1. Từ app, **một lệnh** SSH vào server là ngay lập tức cả server (apt/dnf, container engine, shell) ra được internet **thông qua máy đang chạy app**.
2. Khi ngắt phiên (chủ động, mất mạng, app crash, server reboot), server **trở về đúng trạng thái ban đầu**: không còn cấu hình nào, không còn đường ra nào.
3. Bảo mật chặt:
   - chỉ những domain cần thiết mới được ra ngoài;
   - các user khác trên server không dùng ké được;
   - server không chọc ngược được vào laptop hay LAN của laptop;
   - mọi thứ đều có audit log ở cả hai phía.

---

## 2. Phạm vi

### 2.1 Server đích (chỉ Linux)

| Tier | Distro | Ghi chú |
|---|---|---|
| 1 | Ubuntu 20.04 / 22.04 / 24.04, Debian 11 / 12 | apt |
| 1 | Proxmox VE 7 / 8 | apt, có quy tắc riêng (mục 8.5, 9) |
| 1 | Oracle Linux 8 / 9, RHEL 8 / 9, Rocky / AlmaLinux 8 / 9 | dnf, SELinux enforcing |
| 1 | Oracle Linux 7, CentOS 7, RHEL 7 | yum, systemd 219 → chế độ legacy |
| 1 | Fedora | dnf |
| 1 | openSUSE Leap 15 / SLES 15 | zypper (đọc proxy từ biến môi trường) |
| 1 | Alpine 3.x | apk (đọc proxy từ biến môi trường), BusyBox, OpenRC, doas, không có bash |
| 1 | Debian/Devuan chạy sysvinit, máy không có systemd | chế độ legacy |

**Phạm vi (người dùng, 2026-12-16):** mọi tính năng phải chạy trên các bản Linux phổ biến ở bảng trên, có systemd hay không, GNU hay BusyBox. Distro ít dùng (Arch, Void, Gentoo, Slackware…) không làm riêng.

- Nhận diện distro qua `/etc/os-release` (`ID`, `ID_LIKE`, `VERSION_ID`).
- Proxmox: os-release ghi là Debian, nên nhận diện thêm qua `/usr/bin/pveversion` hoặc thư mục `/etc/pve`.
- CPU: x86_64 và aarch64. Guard viết bằng POSIX sh (chạy được trên dash, BusyBox ash, bash) nên không phụ thuộc kiến trúc.

### 2.2 Máy chạy app (client)

- Linux là nền tảng chính. Go cross-compile được sang macOS/Windows nhưng không bắt buộc ở v1.
- Chỉ cần quyền user thường trên laptop, không cần root.

### 2.3 Yêu cầu tối thiểu trên server

- OpenSSH server cho phép TCP forwarding với user này (`AllowTcpForwarding yes` hoặc `remote`).
- `/bin/sh` POSIX (dash, BusyBox ash hoặc bash), `awk`, `sed`, `grep`, `flock` (util-linux hoặc BusyBox), `sha256sum`, `install`, `mktemp`; `ip` nếu có (để tính `no_proxy`), `logger` nếu có (để ghi log).
- sudo, hoặc doas khi máy không có sudo (Alpine).
- Có `nft`, hoặc `iptables` kèm module `owner`. Alpine mặc định không có cả hai: phải `apk add nftables` (hoặc `iptables`) trước, vì không có firewall thì không mở phiên (mục 10).

---

## 3. Thuật ngữ

- **App**: binary `lawbridge` chạy trên laptop.
- **Guard**: script `proxy-guard` cài sẵn trên server, chạy bằng root.
- **Phiên (session)**: khoảng thời gian từ lúc guard apply cấu hình đến lúc revert. Mỗi phiên có `session_id` ngẫu nhiên.
- **Profile**: một tập allowlist domain/port phía app (ví dụ `ubuntu`, `ceph`, `pypi`).

---

## 4. Kiến trúc

```
 Internet
    ▲  (chỉ domain trong allowlist)
    │
┌───┴─────────────────────────── Laptop ──────────────────────────────┐
│ lawbridge (Go, 1 binary)                                               │
│  ├─ SSH client (x/crypto/ssh)                                       │
│  ├─ Proxy engine: HTTP proxy (CONNECT + GET/HEAD), Basic auth token │
│  ├─ Policy: allowlist domain/port, chặn IP private, giới hạn        │
│  ├─ Session controller: nói chuyện với guard qua stdin/stdout       │
│  └─ Audit log                                                       │
└───▲─────────────────────────────────────────────────────────────────┘
    │ Một kết nối SSH duy nhất, gồm:
    │   - remote forward : 127.0.0.1:<port> (server) → proxy (laptop)
    │   - exec channel   : sudo proxy-guard start (điều khiển + heartbeat)
    │   - session channel: shell tương tác (PTY)
┌───┴─────────────────────────── Server ──────────────────────────────┐
│ sshd lắng nghe 127.0.0.1:<port>                                     │
│ systemd transient unit "proxy-session" → proxy-guard session      │
│   apply : firewall theo UID + apt/dnf + shell env + podman/docker   │
│   revert: lệnh stop / EOF / hết heartbeat / ExecStopPost / sweep    │
└─────────────────────────────────────────────────────────────────────┘
```

Đường đi của traffic: tiến trình trên server → `127.0.0.1:<port>` → sshd → kênh SSH → app → internet.

Không có port lắng nghe nào mở ra mạng cluster.

---

## 5. Vòng đời một phiên

Lệnh `lawbridge connect <host>` chạy các bước sau:

1. **Chuẩn bị.** Đọc config. Sinh `session_id` (16 ký tự hex) và `token` (32 ký tự `[A-Za-z0-9]`, lấy từ `crypto/rand`).
2. **SSH vào host.**
   - Xác thực bằng key hoặc ssh-agent.
   - Host key PHẢI khớp known_hosts (mục 7.3).
   - Không xin agent forwarding, không xin X11.
3. **Chọn profile.** Đọc `/etc/os-release` (không cần sudo) để tự thêm profile theo distro (ví dụ `ubuntu`, `oracle`).
4. **Kiểm tra guard.** Chạy `sha256sum /usr/local/sbin/proxy-guard` và so với hash đã ghi lúc `install`. Lệch thì dừng hẳn, báo "guard đã bị thay đổi".
5. **Mở remote forward** `127.0.0.1:<port>`.
   - Port chọn ngẫu nhiên trong [20000, 60999]; thất bại thì thử port khác, tối đa 5 lần.
   - Vẫn lỗi thì báo kèm gợi ý: kiểm tra `AllowTcpForwarding`, SELinux.
6. **Khởi động guard.**
   - Mở exec channel chạy `sudo -n /usr/local/sbin/proxy-guard start`, không cấp PTY.
   - Gửi handshake (mục 8.3), chờ `READY` (timeout 60s).
7. **Báo cáo READY:** module nào đã apply, module nào bị bỏ qua và lý do, phiên hết hạn lúc nào.
8. **Vào phiên.**
   - Mở shell tương tác (PTY, login shell), trừ khi có `--no-shell`.
   - Bắt đầu gửi `hb` mỗi 5 giây.
9. **Kết thúc phiên** khi gặp một trong các điều kiện:
   - shell exit;
   - Ctrl-C (ở chế độ `--no-shell`);
   - hết TTL hoặc idle timeout;
   - người dùng chạy `lawbridge stop <host>`.

   Khi đó app gửi `stop`, chờ `REVERTED ok` (timeout 60s), in kết quả rồi đóng SSH.
10. **Không nhận được `REVERTED ok`** thì app cảnh báo rõ ràng. Lần connect sau, guard sẽ tự sweep trước khi apply và báo lại kết quả.

---

## 6. Đảm bảo "ngắt là sạch"

| Sự cố | Đường proxy | Cấu hình trên server |
|---|---|---|
| Ngắt bình thường | đóng | guard revert khi nhận `stop` |
| Mất mạng, laptop sleep, app bị kill | sshd đóng listener khi kết nối chết; firewall + token vẫn chặn trong lúc chờ | guard thấy EOF trên stdin, hoặc 20s không có `hb` → revert |
| Tiến trình guard bị `kill -9` | — | systemd chạy `ExecStopPost=proxy-guard revert` |
| Quên ngắt | — | `RuntimeMaxSec` = TTL (mặc định 8h); phía app có idle timeout (mặc định 30 phút không có request) |
| Server reboot giữa phiên | listener mất | state trong `/run` tự mất; file trong `/etc` được `proxy-sweep.service` dọn lúc boot theo manifest |
| Phiên trước còn để lại rác | — | `proxy-guard start` luôn sweep trước khi apply; `lawbridge sweep <host>` để chạy tay |

Mọi đường revert PHẢI idempotent. Sau `stop`, guard tự revert, rồi `ExecStopPost` chạy revert thêm một lần nữa; lần thứ hai phải là no-op.

---

## 7. App trên laptop

### 7.1 Ngôn ngữ & thư viện

- Go bản stable mới nhất, build một binary tĩnh (`CGO_ENABLED=0`).
- `golang.org/x/crypto/ssh` cùng các gói con `ssh/agent`, `ssh/knownhosts`; `golang.org/x/term`.
- Guard script và unit file được nhúng vào binary bằng `go:embed`.
- HTTP proxy tự viết (CONNECT + forward GET/HEAD) cho nhỏ gọn, dễ audit. Không dùng framework proxy nặng.

### 7.2 CLI

```
lawbridge install   <host> [--jump host]      # cài guard, sudoers, unit sweep (cần sudo đầy đủ đúng 1 lần)
lawbridge uninstall <host>
lawbridge connect   <host> [--profile ubuntu,ceph] [--apply shell,apt,dnf,podman,docker]
                        [--ttl 8h] [--idle 30m] [--no-shell] [--jump host]
                        [--yes-restart-docker]
lawbridge stop      <host>
lawbridge status    <host>                     # gọi proxy-guard status
lawbridge sweep     <host>                     # dọn rác của phiên cũ
lawbridge log       [--host h] [--since 1h]    # xem audit log phía laptop
lawbridge profiles                             # liệt kê profile
```

- `--apply` mặc định: `shell`, trình quản lý gói tự chọn theo distro (`apt` / `dnf` / `yum`), và `podman` nếu có.
- `docker` và `containerd` **không** nằm trong mặc định vì phải restart service (xem 8.5).
- `<host>` nhận dạng `user@host[:port]`, hoặc alias trong `~/.ssh/config` (đọc HostName, User, Port, IdentityFile, ProxyJump).

### 7.3 Lớp SSH

- **Host key** PHẢI được kiểm tra với `~/.config/lawbridge/known_hosts`, fallback sang `~/.ssh/known_hosts`.
  - Lần đầu gặp host: hiển thị fingerprint SHA256 và bắt người dùng gõ `yes`.
  - Host key lệch: từ chối kết nối. Không có cờ nào để bỏ qua bước này.
- **Auth:** thử ssh-agent (`SSH_AUTH_SOCK`) trước, rồi đến IdentityFile (hỏi passphrase nếu cần). Hỗ trợ key FIDO2 thông qua agent.
- **Không** request agent forwarding, X11, hay bất kỳ forward nào khác ngoài forward của phiên.
- **Keepalive:** gửi `keepalive@openssh.com` mỗi 15s; 3 lần liên tiếp không có phản hồi thì coi như mất kết nối.
- **ProxyJump** (từ M3): dial jump host, rồi `client.Dial("tcp", target)` → `ssh.NewClientConn`.
- **Remote forward:** `client.Listen("tcp", "127.0.0.1:<port>")`. Mỗi `Accept()` trả về một `net.Conn`, đưa thẳng vào proxy engine.

### 7.4 Proxy engine & policy

**Giao thức (HTTP/1.1 proxy):**
- `CONNECT host:port`: tunnel byte-to-byte, **không MITM TLS**.
- `GET`/`HEAD http://...` (absolute-form): forward bình thường. Dùng cho repo apt/yum chạy http, vốn đã được ký GPG.
- Các method khác trên `http://` → trả 405.

**Xác thực:**
- Header `Proxy-Authorization: Basic base64(proxy:<token>)`, so sánh bằng `subtle.ConstantTimeCompare`.
- Sai hoặc thiếu → trả 407 và ghi log.
- 10 lần sai liên tiếp → tự đóng phiên, vì đó có thể là tấn công từ phía server.

**Policy, áp dụng theo thứ tự:**
1. Port đích phải nằm trong allowlist của profile. Mặc định chỉ có 443; port 80 chỉ mở cho domain có cờ `http: true`.
2. Hostname phải khớp allowlist (khớp chính xác, hoặc wildcard hậu tố như `*.ubuntu.com`). Đích là IP literal thì bị từ chối, trừ khi nằm trong `allow_cidrs`.
3. Resolve DNS **trên laptop**. Mọi IP trả về PHẢI nằm ngoài danh sách cấm sau (trừ khi có trong `allow_cidrs`):
   `0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/4, 240.0.0.0/4, ::1/128, fc00::/7, fe80::/10, ::ffff:0:0/96`
4. Dial **đúng IP vừa kiểm tra**, không resolve lại, để chống DNS rebinding.

**Giới hạn:**
- Tối đa 256 kết nối đồng thời mỗi phiên.
- Rate limit băng thông tuỳ chọn (`rate_limit_mbps`).
- Timeout dial 15s; kết nối idle quá 5 phút thì đóng.
- Idle timeout của phiên: không có request nào trong khoảng `--idle` → stop phiên.

### 7.5 Config `~/.config/lawbridge/config.yaml` (mode 0600)

```yaml
defaults:
  ttl: 8h
  idle: 30m
  profiles: [base]
  auto_distro_profile: true
  secret_file_mode: "0600"     # xem 8.5 — đánh đổi giữa bảo mật và tiện dụng
profiles:
  base:      { domains: [] }
  ubuntu:    { domains: ["archive.ubuntu.com", "*.archive.ubuntu.com", "security.ubuntu.com", "ports.ubuntu.com"], http: true }
  debian:    { domains: ["deb.debian.org", "security.debian.org"], http: true }
  proxmox:   { domains: ["download.proxmox.com", "enterprise.proxmox.com"] }
  oracle:    { domains: ["yum.oracle.com", "*.yum.oracle.com"] }
  rhel-like: { domains: ["*.rockylinux.org", "*.almalinux.org", "mirrors.fedoraproject.org", "dl.fedoraproject.org"] }
  ceph:      { domains: ["download.ceph.com", "quay.io", "*.quay.io"] }
  docker:    { domains: ["registry-1.docker.io", "auth.docker.io", "production.cloudflare.docker.com", "download.docker.com"] }
  pypi:      { domains: ["pypi.org", "files.pythonhosted.org"] }
hosts:
  node1:
    guard_sha256: "..."        # ghi tự động bởi `lawbridge install`
    profiles: [ceph]
allow_cidrs: []                # chỉ dùng cho ngoại lệ có chủ đích
```

Danh sách domain trên chỉ là mẫu, cần kiểm chứng lại (mục 15). Từ M4 có lệnh `lawbridge learn`: đọc các request bị deny trong log và gợi ý domain để thêm vào profile.

### 7.6 Audit log phía laptop

- File JSON Lines `~/.local/state/lawbridge/audit.jsonl`, mode 0600.
- Các trường: `ts, host, session_id, event, method, target, resolved_ip, bytes_up, bytes_down, duration_ms, reason`.
- `event` nhận một trong: `session_start | request | deny | auth_fail | session_end | revert_result`.
- Xoay vòng theo kích thước, ví dụ 50MB × 5 file.

---

## 8. proxy-guard (server)

**Tên trên server (yêu cầu của người dùng, 2026-12-14):** không file, thư mục, unit, bảng firewall, tag log, user proxy hay chuỗi phiên bản SSH nào trên server được chứa tên app; dùng tên chung `proxy-guard` / `proxy`. Chuỗi phiên bản SSH là `SSH-2.0-Go`. Bản cũ (tên `lawbridge-*`) được `install.sh` / `uninstall.sh` dọn: guard cũ sweep trước (từ chối nếu phiên của nó đang chạy), rồi xoá file của nó; app báo guard cũ là "cần cài lại".

### 8.1 File được cài bởi `lawbridge install`

| Path | Owner / mode | Nội dung |
|---|---|---|
| `/usr/local/sbin/proxy-guard` | root:root 0755 | script POSIX sh (`#!/bin/sh`) |
| `/etc/sudoers.d/proxy-guard` | root:root 0440 | xem bên dưới; PHẢI qua `visudo -cf` trước khi đặt vào |
| `/etc/doas.d/proxy-guard.conf` (hoặc block `# BEGIN/END proxy-guard` trong `/etc/doas.conf`) | root:root 0400 | chỉ khi máy không có sudo (Alpine): `permit nopass <user> as root cmd /usr/local/sbin/proxy-guard args start` (và `status`, `sweep`); PHẢI qua `doas -C` |
| `/etc/systemd/system/proxy-sweep.service` | root:root 0644 | oneshot `proxy-guard sweep --boot`, `WantedBy=multi-user.target`, `Before=apt-daily.service dnf-makecache.service` |
| `/etc/init.d/proxy-sweep` | root:root 0755 | thay cho unit trên máy OpenRC (Alpine): service `default` chạy `proxy-guard sweep --boot` |
| `/etc/cron.d/proxy-sweep` | root:root 0644 | thay cho unit trên máy không có systemd lẫn OpenRC: `@reboot root proxy-guard sweep --boot` |
| `/var/lib/proxy-guard/` | root:root 0700 | manifest và backup |

Nội dung sudoers:

```
Defaults!/usr/local/sbin/proxy-guard !requiretty
<user> ALL=(root) NOPASSWD: /usr/local/sbin/proxy-guard start, /usr/local/sbin/proxy-guard status, /usr/local/sbin/proxy-guard sweep
```

- sudo-rs (mặc định từ Ubuntu 25.10) không có thiết lập `requiretty`, không bao giờ đòi tty, và `visudo` của nó từ chối cả file nếu gặp dòng `Defaults` ở trên. `install` thử file có dòng đó trước; `visudo -cf` không nhận thì đặt file chỉ có dòng NOPASSWD (đã kiểm chứng trên Ubuntu 26.04, sudo-rs 0.2.13).
- `install` cần sudo đầy đủ đúng một lần: app mở PTY để người dùng gõ mật khẩu sudo nếu có.
- Cài xong, app ghi `guard_sha256` vào config local.
- `uninstall` chạy sweep trước, sau đó gỡ sạch mọi file ở bảng trên.
- Boot sweep: unit systemd nếu có systemd; service OpenRC nếu có `rc-update`; còn lại dòng `@reboot` trong `/etc/cron.d/proxy-sweep`. Không có cả ba (ví dụ container) thì `install` báo `NOTE`, và rác của lần reboot được dọn khi phiên kế tiếp bắt đầu.
- sudo hay doas: có sudo thì dùng sudo; không có thì dùng doas. App chạy lệnh qua `sh -c 'if command -v sudo …; then exec sudo …; else exec doas …; fi'` nên server dùng loại nào cũng được, login shell là gì cũng được. doas đặt `DOAS_USER`; guard lấy UID từ đó thay cho `SUDO_UID`.

### 8.2 Subcommand

| Lệnh | Ai gọi | Việc làm |
|---|---|---|
| `start` | app, qua sudo | kiểm tra lock, sweep rác cũ, chọn chế độ (systemd / legacy), khởi chạy `session` và nối stdin/stdout của nó về kênh SSH |
| `session` | nội bộ | đọc handshake → apply → vòng lặp heartbeat → revert |
| `revert` | ExecStopPost / nội bộ | revert theo manifest của phiên hiện tại; idempotent |
| `sweep [--boot]` | app / unit lúc boot | revert mọi mục còn trong manifest, bất kể thuộc phiên nào |
| `status` | app | báo có phiên đang chạy không; file nào, firewall rule nào còn sót |

`revert` và `sweep` PHẢI idempotent và không bao giờ dừng giữa chừng: bước nào lỗi thì log lại rồi làm tiếp bước sau.

### 8.3 Giao thức app ↔ guard

Giao tiếp qua stdin/stdout, dạng text theo dòng. Không dùng JSON để khỏi phụ thuộc `jq`.

**App → guard.** Handshake là các dòng `key=value`, kết thúc bằng `go`:

```
v=1
session=<16 hex>
port=<20000-60999>
token=<32 ký tự [A-Za-z0-9]>
ttl=<số giây, 60..86400>
apply=shell,apt,podman          # enum: shell,apt,dnf,yum,zypper,apk,podman,docker,containerd
restart_ok=0|1                  # người dùng đã xác nhận cho restart docker/containerd
client=<IP của laptop do app báo, chỉ dùng để ghi log>
no_proxy_extra=<host/CIDR cách nhau bởi dấu phẩy, tuỳ chọn>
go
```

Sau handshake, app gửi `hb` mỗi 5 giây và `stop` khi muốn kết thúc.

**Guard → app:**

```
INFO <text>
WARN <module> <text>
READY distro=<id> version=<v> mode=<systemd|legacy> applied=<list> skipped=<module:lý do,...> expires=<epoch>
ERR <code> <text>
REVERTED ok|partial <chi tiết>
```

**Kiểm tra đầu vào là yêu cầu bảo mật BẮT BUỘC**, vì guard chạy bằng root mà input lại đến từ user:

- **Regex chặt cho từng giá trị:** `^[0-9]+$` (port, ttl), `^[A-Za-z0-9]{32}$` (token), `^[0-9a-f]{16}$` (session), enum cho `apply`, `^[A-Za-z0-9.,:/_-]{0,512}$` (no_proxy_extra), regex IP cho `client`.
- **Từ chối ngay:** gặp key lạ, thiếu key, hay dòng dài quá 1024 byte → trả `ERR` và thoát, chưa apply gì cả.
- **Không thực thi input:** không `eval`, không `source` input; biến luôn được quote.
- **UID được dùng proxy do guard tự tính**, không nhận từ app: `0`, UID của `_apt` (nếu có), và `$SUDO_UID`.
- **`no_proxy` do guard tự sinh:** `localhost,127.0.0.1,::1`, hostname, FQDN, các CIDR trên interface (lấy từ `ip -o addr`), cộng thêm `no_proxy_extra`.

### 8.4 Chế độ chạy

**systemd mode** (systemd ≥ 239 và đã kiểm chứng được `systemd-run --pipe`). Lệnh `start` chạy:

```
systemd-run --unit=proxy-session --pipe --wait --collect \
  -p RuntimeMaxSec=<ttl> \
  -p ExecStopPost="/usr/local/sbin/proxy-guard revert" \
  /usr/local/sbin/proxy-guard session
```

stdin/stdout của unit được nối thẳng về kênh SSH.

**legacy mode** (systemd < 239 như EL7, hoặc không có systemd: OpenRC, sysvinit, container):
- `session` chạy trực tiếp dưới sudo/doas (cùng tiến trình với `start`), với trap revert khi EXIT/HUP/INT/TERM.
- Spawn thêm một watcher tách rời (`setsid proxy-guard watch <session> <pid> <expires>`, lệnh nội bộ, sudoers không cho gọi) theo dõi PID của session. Session biến mất mà chưa có cờ `/run/proxy-guard/reverted` thì watcher chờ lock rồi chạy `revert`.
- TTL cũng do watcher thực thi: quá `expires` + 15 giây mà session còn sống thì TERM, 30 giây sau KILL, rồi revert.
- Mọi tiến trình con của session đóng fd của lock, để lock được nhả ngay khi session chết.

**Đọc heartbeat không cần `read -t`** (POSIX sh không có): một tiến trình con đọc stdin, mỗi `hb` tạo file `/run/proxy-guard/hb.<session>`, `stop`/EOF ghi `ctl.<session>`; vòng lặp chính mỗi giây xem hai file đó. Handshake cũng có watchdog 30 giây thay cho `read -t 30`.

**Lock:** tiến trình `session` giữ `flock -n /run/proxy-guard/lock`. Nếu đã có phiên khác → trả `ERR busy session=<id> user=<u> since=<t>`.

**Vòng lặp chính của session** (minh hoạ):

```bash
parse_handshake || { echo "ERR bad_handshake"; exit 1; }
apply_all
echo "READY ..."
last_verify=$SECONDS
while read -r -t 20 msg; do
  [ "$msg" = stop ] && break
  if (( SECONDS - last_verify >= 30 )); then verify_all_or_heal; last_verify=$SECONDS; fi
done
revert_all && echo "REVERTED ok"
```

### 8.5 Các module apply/revert

Mỗi module có 4 hàm: `detect` (module có áp dụng được trên máy này không), `apply`, `revert`, `verify`. Module nào `detect` thất bại thì liệt kê trong `skipped=` kèm lý do, nhưng không làm hỏng cả phiên.

**Quy tắc cho bí mật (token):**
- Token chỉ được nằm trong file mode `secret_file_mode` (mặc định 0600 root, hoặc 0400 owner=uid) hoặc trong env của tiến trình.
- **Không** đặt trong argv, **không** dùng `Environment=` trong unit (lộ qua `systemctl show`), **không** dùng `systemctl set-environment`, **không** ghi vào file world-readable, **không** ghi vào log.
- Proxy URL có dạng `http://proxy:<token>@127.0.0.1:<port>`.
- **Đánh đổi cần biết:** với file 0600, user thường chạy `apt list`, `dnf list` hay rootless `podman` mà không sudo sẽ gặp lỗi quyền đọc trong lúc phiên mở. Mặc định chấp nhận điều này (ưu tiên bảo mật) và báo trong READY. Nếu đặt `secret_file_mode: "0644"`, firewall theo UID là lớp bảo vệ duy nhất còn lại; app phải cảnh báo rõ điều đó khi đọc config.

**`firewall`** — luôn bật, không tắt được.
- Apply, nếu có nft: tạo table riêng `inet proxy_guard` với chain hook `output`, rule:
  `oif "lo" tcp dport <port> meta skuid != { <uids> } reject`
- Apply, nếu không có nft: dùng iptables, tạo chain `LAWBRIDGE` và rule `-A OUTPUT -o lo -p tcp --dport <port> -j LAWBRIDGE`. Trong chain: `RETURN` cho từng `-m owner --uid-owner <uid>`, cuối cùng `REJECT`.
- Không có cả nft lẫn iptables → trả `ERR` và không mở phiên (fail-closed).
- Revert: `nft delete table inet proxy_guard`, hoặc gỡ rule jump rồi xoá chain.

**`shell`** — mọi distro.
- Apply:
  - `/etc/profile.d/zz-proxy.sh` (0644, **không chứa token**). File này chỉ làm hai việc: nếu đọc được `/run/proxy-guard/env.$(id -u)` thì `source` nó; với shell tương tác thì in một dòng banner `[proxy] internet qua <user>@<client> đến HH:MM`.
  - `/run/proxy-guard/env.<uid>` (0400, owner = uid) cho mỗi UID được phép, chứa `export http_proxy https_proxy HTTP_PROXY HTTPS_PROXY no_proxy NO_PROXY`.
- Revert: xoá cả hai.

**`apt`** — Debian / Ubuntu / Proxmox.
- Apply:
  - Ghi `/etc/apt/apt.conf.d/99proxy` gồm `Acquire::http::Proxy` và `Acquire::https::Proxy`.
  - Với mỗi host repo nội bộ, thêm `Acquire::http::Proxy::<host> "DIRECT";` (và tương tự cho https). Host repo lấy từ `sources.list`, `sources.list.d/*.list` và `*.sources` (deb822). Host được coi là nội bộ khi resolve ra IP private hoặc tên không có dấu chấm.
- Revert: xoá file.

**`dnf`** — EL8/9, OL8/9.
- Apply:
  - Chèn block có marker `# BEGIN proxy-guard <session>` … `# END proxy-guard <session>` vào section `[main]` của `/etc/dnf/dnf.conf`, gồm: `proxy=`, `proxy_username=proxy`, `proxy_password=<token>`, `proxy_auth_method=basic`.
  - Ghi mode gốc của file vào manifest, rồi chmod theo `secret_file_mode` trong suốt phiên.
  - Repo có `baseurl` nội bộ: chèn block marker tắt proxy vào section của repo đó (cú pháp cần kiểm chứng, mục 15).
  - `restorecon` các file đã sửa nếu SELinux đang bật.
- Revert: xoá các block marker, trả lại mode gốc, chạy `restorecon`.

**`yum`** — EL7/OL7. Giống `dnf` nhưng trên file `/etc/yum.conf`.

**`zypper`** — SUSE / openSUSE; **`apk`** — Alpine.
- Cả hai chỉ đọc proxy từ biến môi trường (`http_proxy`, `https_proxy`…), không có file cấu hình proxy riêng. `/etc/sysconfig/proxy` của SUSE bị mọi login shell `source`, nên không được ghi token vào đó.
- Apply: không ghi file nào. Module cần `shell` đã apply (biến môi trường cho root và user); thiếu `shell` thì skip với lý do `needs-shell`. Host repo nội bộ (`/etc/zypp/repos.d/*.repo`, `/etc/apk/repositories`) được thêm vào `no_proxy`.
- sudo và doas mặc định xoá biến môi trường, nên guard gửi WARN: chạy từ login shell root (`sudo -i`, `su -`) hoặc `sudo -E zypper|apk …`.
- Revert: không có gì riêng (biến nằm trong file của module `shell`).

**`podman`** — máy có podman.
- Apply: ghi `/etc/containers/containers.conf.d/99-proxy.conf` với nội dung:
  - `[engine] env = ["HTTP_PROXY=…", "HTTPS_PROXY=…", "NO_PROXY=…"]`
  - `[containers] http_proxy = false` — để container tạo ra trong phiên không mang theo biến proxy sẽ chết sau khi ngắt.
- Podman không hỗ trợ thư mục drop-in → skip module, kèm WARN.
- Revert: xoá file.

**`docker`** — máy có dockerd.
- Chỉ apply khi có `--apply docker` **và** thoả một trong hai: live-restore đang bật, hoặc có `restart_ok=1`.
- Apply:
  - Drop-in `/run/systemd/system/docker.service.d/99-proxy.conf` với nội dung `[Service]` + `EnvironmentFile=/run/proxy-guard/docker.env` (file env mode 0600).
  - Chạy `systemctl daemon-reload`, rồi restart docker.
- Revert: xoá drop-in và file env, `daemon-reload`, restart docker (cùng điều kiện như lúc apply).

**`containerd`** — máy có containerd. Giống `docker`, áp dụng cho `containerd.service`.

**Quy tắc riêng cho Proxmox:**
- **KHÔNG BAO GIỜ** sửa bất cứ thứ gì trong `/etc/pve/`. Đó là pmxcfs, được đồng bộ ra cả cluster (kể cả `datacenter.cfg`, nơi có `http_proxy`).
- **KHÔNG** restart các dịch vụ `pve*`, `corosync`, `ceph*`.
- Hệ quả: ở v1, `pveam` và việc tải template qua GUI không đi qua proxy. Báo điều này trong READY: `WARN proxmox pveam-not-covered`.

**Node Ceph** (nhận diện khi có `cephadm` hoặc các unit `ceph-*`): module `docker`/`containerd` PHẢI đòi người dùng xác nhận hai lần. Nếu không có live-restore, restart dockerd đồng nghĩa với restart mọi daemon Ceph trên host đó.

### 8.6 Manifest & quy tắc revert

**Định dạng:** `/var/lib/proxy-guard/manifest` (0600), mỗi dòng có dạng:

```
session|module|action|path|orig_mode|written_sha256|backup_path
```

`action` nhận một trong: `create` (file mới do guard tạo), `block` (chèn block marker vào file có sẵn), `chmod`, `fw`, `svc-restart`, `mkdir` (thư mục do guard tạo, ví dụ `containers.conf.d`).

**Ghi manifest trước khi thay đổi:** ghi dòng manifest và fsync xong rồi mới động vào hệ thống (write-ahead).

**Revert theo thứ tự ngược lại:**
- `create`: chỉ xoá khi sha256 hiện tại bằng `written_sha256`. Khác nghĩa là ai đó đã sửa file → giữ nguyên và WARN.
- `block`: xoá đúng đoạn nằm giữa marker của session. Không tìm thấy marker → WARN.
- `chmod`: trả lại mode gốc.
- `mkdir`: xoá thư mục nếu nó rỗng; còn file của người khác thì giữ nguyên.
- `fw`: xoá table/chain.
- `svc-restart`: `daemon-reload` rồi restart lại service.

**Sau khi revert xong:**
- xoá các dòng của session khỏi manifest;
- xoá `/run/proxy-guard/*` thuộc session;
- nhả lock;
- tạo cờ `/run/proxy-guard/reverted`.

**Backup:** trước khi chèn block, chép bản gốc của file vào `/var/lib/proxy-guard/backup/<session>/` để có thể khôi phục thủ công. `sweep` dọn các backup cũ hơn 30 ngày.

### 8.7 Tự chữa (self-heal) trong phiên

- Cứ 30 giây trong vòng lặp heartbeat, guard chạy `verify` cho từng module.
- Firewall rule bị mất (ví dụ do `firewall-cmd --reload`, hoặc người khác `nft flush ruleset`) → apply lại ngay và gửi WARN về app.
- Không apply lại được firewall → revert toàn bộ và kết thúc phiên (fail-closed).

---

## 9. Ghi chú theo distro

**Ubuntu / Debian**
- apt tải gói dưới user `_apt`, nên UID này PHẢI nằm trong danh sách UID được phép; nếu không, firewall sẽ chặn chính apt.
- Repo có thể ở định dạng deb822 (`*.sources`), parser phải đọc được cả hai định dạng.
- Ubuntu 25.10 trở đi dùng sudo-rs: `sudo -n` báo "interactive authentication is required", không phải "a password is required"; xem thêm mục 8.1 về `requiretty`.

**Proxmox VE**
- os-release ghi là Debian; nhận diện thêm qua `pveversion`.
- Repo `enterprise.proxmox.com` cần subscription; lỗi 401 khi không có subscription là bình thường, không phải lỗi của proxy.
- pve-firewall dùng iptables; table `inet proxy_guard` của nft chạy song song với nó — cần kiểm chứng (mục 15).

**Oracle Linux / RHEL / Rocky / Alma 8–9**
- SELinux enforcing: chạy `restorecon` sau mỗi lần tạo hoặc sửa file trong `/etc`; kiểm chứng sshd có bind được port ngẫu nhiên không (mục 15).
- firewalld dùng backend nftables. Table riêng của lawbridge không do firewalld quản lý, nhưng vẫn PHẢI có self-heal.
- cephadm mặc định dùng podman.

**EL7 / OL7**
- systemd 219 → chạy legacy mode.
- Dùng yum; OpenSSH 7.4.
- sudoers có thể bật `requiretty` (đã xử lý bằng `!requiretty` cho guard).
- Thường dùng iptables thay vì nft. nft của EL7 là 0.8: không đọc rule từ stdin (guard luôn ghi rule ra file `/run/proxy-guard/nft.rules` rồi `nft -f`), và khi có iptables kèm module owner thì guard chọn iptables thay cho nft cũ hơn 0.9.

**Oracle Linux (7, 8, 9)**
- os-release: `ID="ol"`, `ID_LIKE="fedora"`; profile `ol` (yum.oracle.com). OL7 dùng yum, OL8/9 dùng dnf; OL8 có systemd 239 nên chạy systemd mode, OL7 chạy legacy mode (đã kiểm chứng trong container OL7.9, 8.10, 9.9, cả hai mode).
- Repo viết `baseurl=https://yum$ociregion.$ocidomain/...`: ngoài Oracle Cloud là `yum.oracle.com`. Trên máy OCI, host là `yum.<region>.oci.oraclecloud.com`, không nằm trong profile mặc định (không thêm `*.oci.oraclecloud.com` vì quá rộng): thêm đúng host đó vào config.
- Cấu hình mạng: OL8/9 dùng NetworkManager, OL7 dùng network-scripts (ifcfg); nhận diện theo công cụ có trên máy, không theo ID distro.

**SUSE / openSUSE**
- zypper (libzypp/curl) dùng `http_proxy` từ môi trường khi `/etc/sysconfig/proxy` để `PROXY_ENABLED="no"` (đã kiểm chứng trên Leap 15.6).
- sudoers mặc định không giữ biến proxy (`env_keep` không có chúng).

**Alpine**
- Không có bash: guard và mọi script phía server là POSIX sh, chạy trên BusyBox ash.
- Thường có doas thay sudo; doas đọc `/etc/doas.d/*.conf`.
- Không có nft lẫn iptables khi mới cài: phải `apk add nftables` trước khi mở phiên (fail-closed).
- Init là OpenRC: boot sweep là service `/etc/init.d/proxy-sweep`.

**Máy không có systemd (Debian/Devuan sysvinit, container)**
- Chạy legacy mode (mục 8.4); boot sweep qua `/etc/cron.d` nếu có.

---

## 10. Checklist bảo mật (tất cả đều PHẢI)

1. Host key pinning, không có cách nào bỏ qua.
2. Không agent forwarding, không X11, không forward nào thừa.
3. Toàn vẹn của guard: kiểm tra hash mỗi lần connect; file thuộc root, mode 0755; thư mục cha không cho user ghi.
4. sudoers chỉ cho phép đúng 3 lệnh của guard, với tham số cố định.
5. Input của guard được validate chặt theo mục 8.3, không bao giờ `eval`.
6. Token sinh ngẫu nhiên cho mỗi phiên; không nằm trong argv, không trong file world-readable, không đọc được qua `systemctl show`, không có trong log.
7. Firewall theo UID là lớp kiểm soát chính trên server; token là lớp thứ hai. Không dựng được firewall thì không mở phiên.
8. Proxy phía laptop: allowlist domain + port, chặn IP private/loopback/link-local/multicast, dial đúng IP đã kiểm tra, không MITM.
9. 407 lặp lại liên tục → tự ngắt phiên.
10. TTL cứng và idle timeout.
11. Mỗi server chỉ một phiên tại một thời điểm (lock).
12. Có audit log ở cả hai phía.
13. Không bao giờ sửa `/etc/pve`. Không restart dịch vụ cluster (pve, corosync, ceph); chỉ docker/containerd được restart, và phải có xác nhận rõ ràng.
14. Mọi thay đổi trên server đều có trong manifest và revert được.

---

## 11. Logging trên server

- Ghi bằng `logger -t proxy-guard -p authpriv.notice` cho các sự kiện:
  - session start: `SUDO_USER`, `SUDO_UID`, `client` do app báo (chỉ để tham khảo), TTL, các module;
  - kết quả apply của từng module;
  - WARN;
  - kết quả revert;
  - sweep.
- Không bao giờ log token.

---

## 12. Cấu trúc repo đề xuất

```
lawbridge/
├─ cmd/lawbridge/main.go
├─ internal/
│  ├─ cli/            # parse lệnh
│  ├─ config/         # config.yaml, known_hosts riêng
│  ├─ sshx/           # dial, auth, hostkey, jump, keepalive, PTY shell, remote listen
│  ├─ proxy/          # HTTP proxy, auth, policy, resolver, limiter
│  ├─ session/        # handshake + heartbeat với guard, state machine của phiên
│  ├─ install/        # cài/gỡ guard, sudoers, unit
│  └─ audit/
├─ guard/
│  ├─ proxy-guard             # bash, nhúng vào binary bằng go:embed
│  ├─ proxy-sweep.service
│  └─ tests/                   # bats-core
├─ test/
│  ├─ e2e/                     # kịch bản chạy với VM/container đích
│  └─ distros/                 # định nghĩa VM/container cho từng distro
└─ docs/
```

---

## 13. Milestones

**M1 — Lõi chạy được (Ubuntu 22.04/24.04)**
- `install`, `connect` với các module `firewall`, `shell`, `apt`.
- Proxy CONNECT + GET có auth và policy.
- Heartbeat, systemd mode.
- Revert đúng trong cả 6 tình huống ở mục 6.
- Audit log hai phía.

**M2 — Đa distro**
- Debian 11/12, Proxmox VE 7/8, OL/RHEL/Rocky/Alma 8/9 (`dnf`, SELinux).
- Module `podman`.
- `status`, `sweep`, self-heal, fallback iptables.

**M3 — Vận hành**
- `docker`/`containerd` kèm các rào chắn.
- ProxyJump, đọc `~/.ssh/config`.
- Idle timeout, rate limit, `lawbridge log`.
- Legacy mode cho EL7.

**M4 — Sau**
- Fan-out nhiều node bằng một lệnh: `lawbridge fleet connect -i inventory` (mỗi node một phiên riêng qua ProxyJump).
- `lawbridge learn`.
- GUI. *(Làm sớm theo yêu cầu của chủ dự án ngày 2026-12-11: app desktop Windows (`cmd/lawbridge-gui`, Wails v2 + xterm.js), gồm danh sách server và tab terminal SSH; phát hành dạng thư mục portable và bộ cài Inno Setup (mặc định cài cho người dùng hiện tại, không cần quyền admin). Đăng nhập bằng key, ssh-agent hoặc mật khẩu gõ mỗi lần; mật khẩu không bao giờ được lưu. Chức năng uplink chưa có trong GUI.)*
- Cache pull-through (apt/rpm/registry) trên laptop.
- Transparent mode (tun2socks), chỉ bật khi người dùng chọn.
- SUSE/zypper.

---

## 14. Kiểm thử & tiêu chí nghiệm thu

Chạy cho mỗi distro Tier 1, trên VM thật hoặc container có systemd (Proxmox nên dùng VM).

**1. Snapshot trước/sau**
- Trước khi connect, lưu sha256 + mode của: `/etc/apt`, `/etc/dnf`, `/etc/yum.conf`, `/etc/profile.d`, `/etc/containers`, `/etc/systemd/system`, `/run/systemd/system`, cùng ruleset nft/iptables.
- Sau mỗi kịch bản bên dưới, snapshot PHẢI giống hệt bản trước, và `proxy-guard status` phải báo sạch.

**2. Kịch bản ngắt phiên**
- `stop` bình thường.
- `kill -9` app.
- Chặn mạng phía laptop 60 giây.
- `kill -9` tiến trình guard.
- Reboot server giữa phiên.
- Hết TTL (đặt TTL 2 phút).
- Idle timeout.

**3. Chức năng**
- `apt-get update` / `dnf makecache` chạy thành công qua proxy.
- `podman pull quay.io/...` thành công.
- Repo nội bộ vẫn đi thẳng, không qua proxy.

**4. Bảo mật**

| Kịch bản | Kết quả mong đợi |
|---|---|
| User local khác (`useradd t`) chạy `curl -x http://127.0.0.1:<port> https://...` | bị firewall reject |
| Đúng UID nhưng sai token | 407; sau 10 lần, phiên tự đóng |
| CONNECT tới domain ngoài allowlist | 403 |
| CONNECT tới port 22 | 403 |
| Domain trong allowlist nhưng DNS trả về IP private (giả lập bằng `/etc/hosts` trên laptop) | 403 |
| Handshake độc: `port=1;id`, `apply=shell;id`, một dòng 10KB | `ERR`, không có thay đổi nào trên server |
| Sửa một byte trong guard | `connect` từ chối |
| `firewall-cmd --reload` hoặc `nft delete table inet proxy_guard` trong lúc phiên chạy | rule được dựng lại trong ≤ 30s |
| `ps aux`, `systemctl show proxy-session`, đọc `/etc/profile.d/zz-proxy.sh` bằng user thường | không thấy token |

**5. Unit test**
- Go: policy (bảng host/IP/port), parser config, state machine của phiên.
- bats: parser handshake và từng module của guard (chạy trong container).

---

## 15. Điểm cần kiểm chứng khi build (không được giả định)

- `systemd-run --pipe --wait --collect` cùng `-p ExecStopPost=` và `-p RuntimeMaxSec=` trên transient service, với systemd 239 (EL8) và 245/247/252. Thiếu tính năng nào thì chuyển sang legacy mode.
- SELinux trên OL/RHEL 8/9 (enforcing): sshd có bind được remote forward trên port ngẫu nhiên không; có AVC denial nào khi guard ghi file hay chạy nft dưới `systemd-run` không.
- Podman trên EL8/EL9 có đọc `containers.conf.d/` không, và `[engine] env` có áp dụng cho `podman pull` do cephadm gọi không.
- Cú pháp tắt proxy cho từng repo trong dnf4 (`proxy=_none_` hay `proxy=` để trống).
- Table nft riêng có chạy song song ổn định với pve-firewall (iptables) và firewalld không, có bị xoá hay ghi đè không.
- Khi client chết, sshd mất bao lâu mới đóng listener của remote forward (phụ thuộc `ClientAliveInterval`). Firewall và heartbeat vẫn bảo đảm an toàn trong lúc chờ, nhưng cần đo và ghi lại.
- Danh sách domain trong các profile mẫu, nhất là CDN của quay.io và Docker Hub.
- Hành vi của apt/dnf/podman khi chạy bằng user thường lúc file chứa token đang để 0600.

---

## 16. Không làm ở v1 (non-goals)

- Không phải VPN, không cho server ra internet tuỳ ý.
- Không MITM TLS, không cache.
- Không chia sẻ proxy cho VM/LXC chạy bên trong Proxmox.
- Không sửa cấu hình sshd của server.
