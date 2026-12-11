# TODO

Deferred work. Spec §0: every postponed NÊN item is recorded here.

## Desktop app (`cmd/lawbridge-gui`)

- PuTTY `.ppk` keys. They are refused today, with instructions to export an
  OpenSSH key from PuTTYgen.
- Pageant as an agent. Only the Windows OpenSSH agent pipe and `SSH_AUTH_SOCK`
  are used today.
- `~/.ssh/config` aliases and ProxyJump (spec §7.2, §7.3; milestone M3).
- Terminal extras: search in scrollback (xterm search addon), clickable links,
  bell, tab reordering, split panes.
- SFTP file transfer.
- Windows version resource (RT_VERSION) in LawBridge.exe, and Authenticode
  signing of the exe and the installer: unsigned files get a SmartScreen
  warning on first run.
- Machines without the WebView2 runtime: Wails offers to download it, which
  needs internet, and the installer does not check for it. For offline
  machines, support a fixed-version runtime folder next to the exe
  (`windows.Options.WebviewBrowserPath`). Translate Wails' runtime messages
  (`windows.Messages`) into Vietnamese.
- Installer: the all-users mode (Program Files, UAC) has not been tested end to
  end. Per-user install, update over an existing install, uninstall, and the
  running-app check were tested.
- A zip of the portable folder for releases. GitHub Releases hold files, not
  folders.
- Settings UI (font, scrollback, theme).
- Desktop builds for macOS and Linux: Wails needs cgo on those platforms.

## Internet uplink (spec M1 and later)

Done: the guard (systemd mode; firewall, shell and apt modules), the session
engine, guard install/uninstall from the app, and the GUI switch per tab.
Tested end to end on an Ubuntu 26.04 VM (`go test -tags lab`, see
`internal/uplink/lab_test.go`). Still to do:

- CLI commands `install`, `connect`, `stop`, `status`, `sweep` (spec §7.2).
  They return "not implemented"; the GUI is the only way in for now. A
  terminal password prompt for `install` needs `golang.org/x/term` (a new
  dependency: ask first).
- Legacy mode for servers without systemd 239 (EL7, spec §8.4). The guard
  refuses them with `no_systemd`.
- Modules `dnf`, `yum`, `podman`, `docker`, `containerd` (spec §8.5). The
  guard reports them as `not-supported-yet`. RHEL-like servers also need
  profiles in `config.yaml`, and SELinux checks (`restorecon`, spec §9).
- Lab runs on the other Tier 1 distros: Debian 12, RHEL/OL/Rocky 8 and 9,
  Proxmox VE (spec §14, §15). Only Ubuntu 26.04 has been run so far.
- `restart_ok` is always 0: nothing restarts a service yet.
- `no_proxy_extra` and `allow_cidrs` per host from `config.yaml`; a settings
  screen for profiles and domains instead of editing the file.
- Show the audit log (`audit.jsonl`) in the app.

## Decisions to confirm with the owner

- First-use host key confirmation in the GUI is a button ("Tin tưởng và kết
  nối"), with Cancel focused by default. Spec §7.3 asks the CLI to make the
  user type `yes`.
- Release builds on GitHub Actions.
- A license for LawBridge itself. The repository has none, so the installer
  shows no license page.
- Version numbers: there are no tags yet, so builds are named after the
  commit (`LawBridge-Setup-<hash>.exe`). Tagging `v0.1.0` names them `0.1.0`.
