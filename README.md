# LawOps

App SSH cho Windows để quản trị server Linux: nhiều tab terminal, file, các
công cụ quản trị có sẵn, và bật Internet tạm thời cho server không có mạng ra
ngoài.

## LawOps làm được gì

- **SSH nhiều tab**: mỗi tab một server, lưu danh sách server, đăng nhập bằng
  SSH key hoặc mật khẩu (không lưu mật khẩu). Gõ một lần cho nhiều server cùng
  lúc.
- **File**: duyệt, tải lên, tải xuống, sửa, xoá file trên server; thư mục cần
  quyền root thì mở bằng sudo.
- **Công cụ quản trị**, mỗi cái một cửa sổ, mở được nhiều cái cùng lúc và kéo
  ra ngoài app được:
  - Tổng quan server: CPU, RAM, ổ đĩa, dịch vụ lỗi, cảnh báo
  - Service & log: bật, tắt, khởi động lại dịch vụ, xem log
  - Cấu hình mạng: IP, gateway, DNS, bond, VLAN, bridge
  - Ổ đĩa & LVM: xem phân vùng, nới rộng ổ
  - Tên máy & giờ: hostname, múi giờ, đồng bộ giờ (NTP)
  - User & SSH key: tạo, xoá, khoá user, đổi mật khẩu, quản lý key, quyền sudo
  - Tường lửa: mở, đóng port, tự hoàn tác nếu lỡ khoá mất SSH
  - SSH tunnel: chuyển tiếp port
  - Chạy lệnh trên nhiều server một lúc
  - Kiểm tra mạng: ping, DNS, port, HTTP, traceroute, port đang mở
- **Internet tạm thời cho server**: server không có mạng ra ngoài vẫn cài được
  gói (apt, dnf, yum, zypper, apk) và kéo image (docker, podman, containerd)
  qua máy đang chạy app. Chỉ vào được các địa chỉ cho phép; tắt đi hoặc mất
  kết nối là server tự trở lại như cũ.
- **An toàn**: host key của server bị đổi thì từ chối kết nối, có nhật ký các
  thao tác.
- **Tự báo khi có bản mới.**

Chạy trên Windows 10/11 (x64 và Arm). Server: các bản Linux phổ biến (Ubuntu,
Debian, Proxmox, RHEL/Rocky/Alma, Fedora, SUSE, Alpine).

## Download

**[Latest release](https://github.com/lawless0910/LawOps/releases/latest)** —
Windows 10/11, x64 and Arm.

*Tải về: mở link trên, tải `LawOps-Setup-<phiên bản>.exe` rồi chạy để cài.
App tự hỏi khi có bản mới.*

- `LawOps-Setup-<version>.exe`: the installer (recommended). It installs for
  the current user, without admin rights.
- `LawOps-<version>-portable.zip`: the same app without installing; unzip and
  run `LawOps\LawOps.exe`.
- `lawops-cli-windows-<arch>.exe`: the command-line tool.
- `HUONG-DAN-SU-DUNG.txt`: user guide (Vietnamese).
- `SHA256SUMS`: checksums of the files above.

The files are not code-signed yet: Windows SmartScreen may say "Windows
protected your PC" on first run; choose "More info", then "Run anyway".

**Updates.** The app checks GitHub for a newer release shortly after it
starts and every 6 hours (click the version at the top of the sidebar to
check now). When there is one, it shows what is new and asks. An installed
copy then downloads the new installer, checks it against the release's
`SHA256SUMS`, installs it and starts again; a portable copy opens the
download page. Only the latest-release lookup and the download go to
GitHub; nothing about you or your servers is sent.

See [docs/SPEC.md](docs/SPEC.md) for the full specification (Vietnamese),
[docs/CO-CHE-HOAT-DONG.md](docs/CO-CHE-HOAT-DONG.md) for how the app and each
tool work, step by step, on Windows and on the server (Vietnamese, with
diagrams), and [docs/TODO.md](docs/TODO.md) for deferred work.

## Desktop app

LawOps for Windows: saved servers on the left, one SSH terminal per tab.

- Log in with an SSH key, the Windows OpenSSH agent, or a password typed when
  connecting. Passwords and passphrases are never stored.
- Choose a key file per saved server, or for quick connect (`user@host[:port]`)
  with the key button beside the box; quick connect keeps using that key until
  you clear it. Without a key file, LawOps tries the agent, then
  `id_ed25519`, `id_ecdsa` and `id_rsa` in `~/.ssh`. PuTTY `.ppk` keys must be
  exported to OpenSSH format with PuTTYgen first.
- The first connection to a server shows its host key fingerprint for you to
  confirm. If a server's key changes later, LawOps refuses to connect; there
  is no override.
- No agent forwarding, X11 or port forwarding.
- Data lives in `%AppData%\lawops`: saved servers (`sessions.json`) and
  LawOps's own `known_hosts`. `~/.ssh/known_hosts` is read, never written.
- Select text to copy it, right-click to paste. Ctrl+C copies when text is
  selected and otherwise interrupts. Pasting text that contains line breaks
  asks first, unless the shell uses bracketed paste.
- Internet for the server in a tab: the "Internet" switch in the status bar
  (or the tab's menu). The first time, LawOps offers to install
  `proxy-guard` on the server, which needs the sudo password once. The
  server's apt and new login shells then go through a proxy in the app, for
  the domains in `config.yaml` only (by default the Ubuntu or Debian
  archives), until you switch it off, close the tab, disconnect, or after
  30 minutes idle or 8 hours. The guard then puts the server back as it was;
  if the connection is lost it does so on its own within about 20 seconds,
  and after a reboot at boot. The tab's menu also removes the guard.
  `config.yaml` and the audit log `audit.jsonl` are in `%AppData%\lawops`.

Two ways to put it on a Windows 10/11 PC, both made by `scripts\build.ps1`:

- Installer, `LawOps-Setup-<version>.exe`, in the folder `LawOps-Setup\`
  together with a user guide in Vietnamese (`HUONG-DAN-SU-DUNG.txt`). To set
  up another PC, copy that folder (the exe alone is enough to install). It
  installs for the current user without admin rights (`%LocalAppData%\Programs\LawOps`), or for all users
  in Program Files if you choose that in its first dialog. It adds a Start
  menu shortcut, optionally a desktop one, and an entry in Settings > Apps to
  uninstall. It installs the x64 or the Arm64 build to match the PC. It refuses
  to update or uninstall while LawOps is running. Uninstalling keeps your
  data in `%AppData%\lawops`. Silent install: `/VERYSILENT /CURRENTUSER`.
- Portable folder, `LawOps\`. Copy it anywhere and run `LawOps.exe`, or
  `ARM64\LawOps.exe` on Windows on Arm. The app shows its version at the top
  of the sidebar.

The app uses the WebView2 runtime that ships with Windows 11 and current
Windows 10. If that runtime is missing, the app offers to download it. Neither
the installer nor the app is code-signed yet, so SmartScreen may warn on first
run; check the file against `SHA256SUMS`.

## Command line

`lawops` does the same from a terminal, on Windows, Linux or macOS:

```
lawops install   <host>             # once per server: needs sudo (asks for the password)
lawops connect   <host> [flags]     # internet for the server until Ctrl+C
lawops stop      <host>             # end a connect from another terminal
lawops status    <host>             # guard installed? session running? leftovers?
lawops sweep     <host>             # undo what an interrupted session left
lawops uninstall <host>
lawops log       [--host h] [--since 1h] [--json]
lawops profiles
```

`<host>` is `user@host[:port]` or a `Host` alias from `~/.ssh/config`, whose
`HostName`, `User`, `Port`, `IdentityFile`, `ProxyJump`, `IdentitiesOnly` and
`IdentityAgent none` are honoured (`Include` and `Match` too). `--jump a,b`
replaces `ProxyJump`. Keys come from ssh-agent and the identity files; a
password is asked for only when the server wants one, and never stored.
`connect` flags: `--profile ubuntu,ceph`, `--apply shell,apt`, `--no-shell`,
`--ttl 8h`, `--idle 30m` (0 = never), `--jump`, `--yes-restart-docker`.

The first time a server is seen, its host key fingerprint is shown and you
must type `yes`. A changed host key is always refused; there is no flag to
skip that check. The command shares its data with the desktop app
(`%AppData%\lawops` on Windows, `~/.config/lawops` elsewhere): trusted
host keys, `config.yaml` and the audit log `audit.jsonl`. `~/.ssh/known_hosts`
is read as well, never written.

## Build

Every binary is a single static executable (no cgo). SSH is built in, so the
target machine needs no OpenSSH client.

Windows (PowerShell). Needs Go. The installer also needs Inno Setup 6.6 or
later (`winget install JRSoftware.InnoSetup`); without it the build skips the
installer with a warning.

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1
# -> dist\LawOps\                            desktop app, portable (x64, ARM64\)
#    dist\LawOps-Setup\                      folder to copy to other PCs:
#        LawOps-Setup-<version>.exe          installer made from dist\LawOps\
#        HUONG-DAN-SU-DUNG.txt                  user guide (installer\setup-guide.txt)
#    dist\cli\lawops-cli-windows-<arch>.exe  command-line tool
#    dist\SHA256SUMS
```

Each build replaces the previous one in `dist\`. The portable folder keeps its
name, so a shortcut to `dist\LawOps\LawOps.exe` always starts the latest
build; a copy running from there during a build keeps running, and its next
start runs the new build. `<version>` is `0.1.0` when the commit is tagged
`v0.1.0`, otherwise what `git describe` prints (a commit hash). The installer
script is `installer\LawOps.iss`; `go generate ./cmd/lawops-gui` makes
its icon and wizard images from `cmd/lawops-gui/logo.png`.

To build the CLI for other platforms, pass
`-Targets windows/amd64,linux/amd64,linux/arm64,darwin/arm64`. The desktop app
is built for Windows x64 and Arm64 only. Windows binaries need Windows 10 or
later.

### Releases

`scripts\release.ps1 -Version 0.2.0 [-NotesFile notes.md]` publishes a
release from a clean, pushed `main`: it builds with that version, zips the
portable folder, and creates the GitHub release and its tag `v0.2.0` with
the files listed under [Download](#download). Versions only go up; the
release text (by default the commit subjects since the previous release) is
what the app's update dialog shows, so write it for users.

## Tests

```powershell
go test ./...
powershell -ExecutionPolicy Bypass -File scripts\uitest.ps1   # desktop UI, in headless Edge
```

The guard's own tests run in Git Bash (`go test ./guard`). The uplink's lab
test runs the real guard on a disposable Linux VM and changes it (installs,
breaks sessions, reboots with `LAWOPS_LAB_REBOOT=1`, uninstalls); never
point it at a real server:

```powershell
$env:LAWOPS_LAB = 'user@vm-address'
$env:LAWOPS_LAB_SUDO_PASSWORD = '...'   # that user's sudo password
go test -tags lab -run TestLab -v -timeout 60m ./internal/uplink
```

It logs in with `testenv\id_ed25519` and checks the host key against
`testenv\known_hosts` (both git-ignored; `LAWOPS_LAB_KEY` and
`LAWOPS_LAB_KNOWN_HOSTS` override them).
