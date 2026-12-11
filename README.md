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

> Status: early development (milestone M1). Not usable yet.

See [docs/SPEC.md](docs/SPEC.md) for the full specification (Vietnamese).
