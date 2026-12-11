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

## Decisions to confirm with the owner

- First-use host key confirmation in the GUI is a button ("Tin tưởng và kết
  nối"), with Cancel focused by default. Spec §7.3 asks the CLI to make the
  user type `yes`.
- How the internet uplink appears in the GUI. It must go through the guard
  and the firewall of §8 and §10, never through a plain SSH remote forward.
- Config format for §7.5 (`config.yaml`): YAML library or JSON.
- Linux test environment for the guard (Docker Desktop/WSL2 or a VM).
- Release builds on GitHub Actions.
- A license for LawBridge itself. The repository has none, so the installer
  shows no license page.
- Version numbers: there are no tags yet, so builds are named after the
  commit (`LawBridge-Setup-<hash>.exe`). Tagging `v0.1.0` names them `0.1.0`.
