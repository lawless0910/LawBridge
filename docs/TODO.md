# TODO

Deferred work. Spec §0: every postponed NÊN item is recorded here.

## Desktop app (`cmd/lawops-gui`)

- PuTTY `.ppk` keys. They are refused today, with instructions to export an
  OpenSSH key from PuTTYgen.
- Pageant as an agent. Only the Windows OpenSSH agent pipe and `SSH_AUTH_SOCK`
  are used today.
- `~/.ssh/config` aliases and jump hosts in the app (spec §7.3, M3). The
  `lawops` command has both (`internal/sshconfig`, `sshx.Config.Jump`).
- Terminal extras: search in scrollback (xterm search addon), clickable links,
  bell, tab reordering, split panes.
- SFTP file transfer.
- Windows version resource (RT_VERSION) in LawOps.exe, and Authenticode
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
- Settings UI (font, scrollback, theme).
- Desktop builds for macOS and Linux: Wails needs cgo on those platforms.
- Tool windows outside the app frame (postponed by the owner, 2026-12-16;
  chosen design: a "pop out" button per tool window). Tried in the real app:
  `window.open('', name, 'popup,…')` opens a real Windows window (Wails v2
  does not handle NewWindowRequested, so WebView2 makes its default popup),
  same-origin with the app, so the main page can move the tool's `<dialog>`
  into it and keep driving it; Go calls from buttons in the popup work.
  To do: copy the CSS as text (the popup's requests to wails.localhost are
  not served) and clone the SVG sprite; make `$()` also search popped-out
  documents; move the tool's sub-dialogs (net-review, fw-review, disk-grow,
  users-create/pw/del) with it and show confirm/input/toast in the focused
  window; Esc and context menu handlers on the popup document; on the
  popup's pagehide close the tool, or bring it back into the app if its
  cancel guard says it is busy; a "dock back" button. Limits: Edge popup
  chrome (light title bar, read-only "about:blank" address bar), and the
  main page's timers are throttled while the app window is minimised. Real
  native windows would need Wails v3 (3.1.0 is stable) and a per-window
  page for tools: a large migration.

## Internet uplink (spec M1 and later)

Done: the guard (systemd mode; firewall, shell and apt modules), the session
engine, guard install/uninstall from the app, the GUI switch per tab, and the
`lawops` command (spec §7.2).
Tested end to end on an Ubuntu 26.04 VM (`go test -tags lab`, see
`internal/uplink/lab_test.go`). Still to do:

- CLI: a jump host's own `ProxyJump` is not followed (only the chain of the
  host typed); `HostKeyAlias`, `UserKnownHostsFile` and `CertificateFile` in
  `~/.ssh/config` are not read; `ProxyCommand` is refused. Secrets are typed
  with echo off through the console API (Windows) or termios (Linux, BSD,
  macOS); other systems read them as typed. `connect` runs in the
  foreground only.
- Legacy mode for servers without systemd 239 (EL7, spec §8.4). The guard
  refuses them with `no_systemd`.
- Modules `docker` and `containerd` (spec §8.5): the guard reports them as
  `not-supported-yet`.
- `dnf`, `yum` and `podman` are built and run on the lab VM against stand-in
  files and commands (`go test -tags lab`, scenario "dnf and podman"), not
  yet on a real EL server. To check there (spec §15): that `proxy=` (empty)
  in a repo section makes dnf go direct (yum gets `proxy=_none_`); that
  podman 3.2 and later read `containers.conf.d` and pass `[engine] env` to
  `podman pull` (cephadm too); SELinux contexts after `restorecon`; what
  `dnf` without sudo does while `dnf.conf` is 0600.
- The RHEL-family profiles (`ol`, `rocky`, `almalinux`, `centos`, `rhel`,
  `fedora`) are named after the os-release ID so they are picked
  automatically; the spec's samples were `oracle` and `rhel-like`. Their
  domains are unverified. Repos that use `mirrorlist` or `metalink` (Rocky,
  Alma, CentOS Stream, EPEL) get mirrors on hosts outside the allowlist;
  such servers need `baseurl` repos or more domains.
- Lab runs on the other Tier 1 distros: Debian 12, RHEL/OL/Rocky 8 and 9,
  Proxmox VE (spec §14, §15). Only Ubuntu 26.04 has been run so far.
- `restart_ok` is always 0: nothing restarts a service yet.
- `no_proxy_extra` and `allow_cidrs` per host from `config.yaml`; a settings
  screen for profiles and domains instead of editing the file.
- Show the audit log (`audit.jsonl`) in the app.

## Decisions to confirm with the owner

- First-use host key confirmation in the GUI is a button ("Tin tưởng và kết
  nối"), with Cancel focused by default. Spec §7.3 asks for typing `yes`,
  which the CLI does.
- Release builds on GitHub Actions.
- A license for LawOps itself. The repository has none, so the installer
  shows no license page.
- Version numbers: there are no tags yet, so builds are named after the
  commit (`LawOps-Setup-<hash>.exe`). Tagging `v0.1.0` names them `0.1.0`.
