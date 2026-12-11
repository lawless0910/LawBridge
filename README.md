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

> Status: early development. The desktop SSH client works; the uplink itself
> (milestone M1) is not built yet.

See [docs/SPEC.md](docs/SPEC.md) for the full specification (Vietnamese) and
[docs/TODO.md](docs/TODO.md) for deferred work.

## Desktop app

`LawBridge-windows-<arch>.exe` is a portable Windows app: saved servers on the
left, one SSH terminal per tab.

- Log in with an SSH key, the Windows OpenSSH agent, or a password typed when
  connecting. Passwords and passphrases are never stored.
- The first connection to a server shows its host key fingerprint for you to
  confirm. If a server's key changes later, LawBridge refuses to connect; there
  is no override.
- No agent forwarding, X11 or port forwarding.
- Data lives in `%AppData%\lawbridge`: saved servers (`sessions.json`) and
  LawBridge's own `known_hosts`. `~/.ssh/known_hosts` is read, never written.
- Select text to copy it, right-click to paste. Ctrl+C copies when text is
  selected and otherwise interrupts. Pasting text that contains line breaks
  asks first, unless the shell uses bracketed paste.

No installation: copy the exe to any Windows 10/11 machine and run it. It uses
the WebView2 runtime that ships with Windows 11 and current Windows 10. If that
runtime is missing, the app offers to download it.

## Build

Every binary is a single static executable (no cgo). SSH is built in, so the
target machine needs no OpenSSH client.

Windows (PowerShell, needs Go):

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1
# -> dist\LawBridge-windows-amd64.exe       desktop app
#    dist\lawbridge-cli-windows-amd64.exe   command-line tool
#    the same for arm64, and dist\SHA256SUMS
```

To build the CLI for other platforms, pass
`-Targets windows/amd64,linux/amd64,linux/arm64,darwin/arm64`. The desktop app
is built for Windows targets only. Windows binaries need Windows 10 or later.

## Tests

```powershell
go test ./...
powershell -ExecutionPolicy Bypass -File scripts\uitest.ps1   # desktop UI, in headless Edge
```
