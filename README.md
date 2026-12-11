# LawBridge

Temporary, allowlisted internet uplink for offline Linux servers, routed over SSH
through the machine running the app.

One command SSHes into a server and gives it (apt/dnf, container engines, shell)
internet access through your laptop. When the session ends — cleanly or not — the
server returns to exactly its original state.

- Only allowlisted domains/ports are reachable; private and loopback IPs are blocked.
- Other local users on the server cannot use the tunnel (per-UID firewall + per-session token).
- The server cannot reach back into the laptop or its LAN.
- Audit logs on both sides.

> Status: early development. The desktop SSH client works, and the uplink
> works from it and from the `lawbridge` command, for apt on Ubuntu and Debian
> servers with systemd, and dnf/yum and podman on the RHEL family (not yet
> tried on a real EL server). docker and containerd are not built yet (see
> docs/TODO.md).

See [docs/SPEC.md](docs/SPEC.md) for the full specification (Vietnamese) and
[docs/TODO.md](docs/TODO.md) for deferred work.

## Desktop app

LawBridge for Windows: saved servers on the left, one SSH terminal per tab.

- Log in with an SSH key, the Windows OpenSSH agent, or a password typed when
  connecting. Passwords and passphrases are never stored.
- Choose a key file per saved server, or for quick connect (`user@host[:port]`)
  with the key button beside the box; quick connect keeps using that key until
  you clear it. Without a key file, LawBridge tries the agent, then
  `id_ed25519`, `id_ecdsa` and `id_rsa` in `~/.ssh`. PuTTY `.ppk` keys must be
  exported to OpenSSH format with PuTTYgen first.
- The first connection to a server shows its host key fingerprint for you to
  confirm. If a server's key changes later, LawBridge refuses to connect; there
  is no override.
- No agent forwarding, X11 or port forwarding.
- Data lives in `%AppData%\lawbridge`: saved servers (`sessions.json`) and
  LawBridge's own `known_hosts`. `~/.ssh/known_hosts` is read, never written.
- Select text to copy it, right-click to paste. Ctrl+C copies when text is
  selected and otherwise interrupts. Pasting text that contains line breaks
  asks first, unless the shell uses bracketed paste.
- Internet for the server in a tab: the "Internet" switch in the status bar
  (or the tab's menu). The first time, LawBridge offers to install
  `lawbridge-guard` on the server, which needs the sudo password once. The
  server's apt and new login shells then go through a proxy in the app, for
  the domains in `config.yaml` only (by default the Ubuntu or Debian
  archives), until you switch it off, close the tab, disconnect, or after
  30 minutes idle or 8 hours. The guard then puts the server back as it was;
  if the connection is lost it does so on its own within about 20 seconds,
  and after a reboot at boot. The tab's menu also removes the guard.
  `config.yaml` and the audit log `audit.jsonl` are in `%AppData%\lawbridge`.

Two ways to put it on a Windows 10/11 PC, both made by `scripts\build.ps1`:

- Installer, `LawBridge-Setup-<version>.exe`, in the folder `LawBridge-Setup\`
  together with a user guide in Vietnamese (`HUONG-DAN-SU-DUNG.txt`). To set
  up another PC, copy that folder (the exe alone is enough to install). It
  installs for the current user without admin rights (`%LocalAppData%\Programs\LawBridge`), or for all users
  in Program Files if you choose that in its first dialog. It adds a Start
  menu shortcut, optionally a desktop one, and an entry in Settings > Apps to
  uninstall. It installs the x64 or the Arm64 build to match the PC. It refuses
  to update or uninstall while LawBridge is running. Uninstalling keeps your
  data in `%AppData%\lawbridge`. Silent install: `/VERYSILENT /CURRENTUSER`.
- Portable folder, `LawBridge\`. Copy it anywhere and run `LawBridge.exe`, or
  `ARM64\LawBridge.exe` on Windows on Arm. The app shows its version at the top
  of the sidebar.

The app uses the WebView2 runtime that ships with Windows 11 and current
Windows 10. If that runtime is missing, the app offers to download it. Neither
the installer nor the app is code-signed yet, so SmartScreen may warn on first
run; check the file against `SHA256SUMS`.

## Command line

`lawbridge` does the same from a terminal, on Windows, Linux or macOS:

```
lawbridge install   <host>             # once per server: needs sudo (asks for the password)
lawbridge connect   <host> [flags]     # internet for the server until Ctrl+C
lawbridge stop      <host>             # end a connect from another terminal
lawbridge status    <host>             # guard installed? session running? leftovers?
lawbridge sweep     <host>             # undo what an interrupted session left
lawbridge uninstall <host>
lawbridge log       [--host h] [--since 1h] [--json]
lawbridge profiles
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
(`%AppData%\lawbridge` on Windows, `~/.config/lawbridge` elsewhere): trusted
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
# -> dist\LawBridge\                            desktop app, portable (x64, ARM64\)
#    dist\LawBridge-Setup\                      folder to copy to other PCs:
#        LawBridge-Setup-<version>.exe          installer made from dist\LawBridge\
#        HUONG-DAN-SU-DUNG.txt                  user guide (installer\setup-guide.txt)
#    dist\cli\lawbridge-cli-windows-<arch>.exe  command-line tool
#    dist\SHA256SUMS
```

Each build replaces the previous one in `dist\`. The portable folder keeps its
name, so a shortcut to `dist\LawBridge\LawBridge.exe` always starts the latest
build; a copy running from there during a build keeps running, and its next
start runs the new build. `<version>` is `0.1.0` when the commit is tagged
`v0.1.0`, otherwise what `git describe` prints (a commit hash). The installer
script is `installer\LawBridge.iss`; `go generate ./cmd/lawbridge-gui` draws
its icon and wizard images.

To build the CLI for other platforms, pass
`-Targets windows/amd64,linux/amd64,linux/arm64,darwin/arm64`. The desktop app
is built for Windows x64 and Arm64 only. Windows binaries need Windows 10 or
later.

## Tests

```powershell
go test ./...
powershell -ExecutionPolicy Bypass -File scripts\uitest.ps1   # desktop UI, in headless Edge
```

The guard's own tests run in Git Bash (`go test ./guard`). The uplink's lab
test runs the real guard on a disposable Linux VM and changes it (installs,
breaks sessions, reboots with `LAWBRIDGE_LAB_REBOOT=1`, uninstalls); never
point it at a real server:

```powershell
$env:LAWBRIDGE_LAB = 'user@vm-address'
$env:LAWBRIDGE_LAB_SUDO_PASSWORD = '...'   # that user's sudo password
go test -tags lab -run TestLab -v -timeout 60m ./internal/uplink
```

It logs in with `testenv\id_ed25519` and checks the host key against
`testenv\known_hosts` (both git-ignored; `LAWBRIDGE_LAB_KEY` and
`LAWBRIDGE_LAB_KNOWN_HOSTS` override them).
