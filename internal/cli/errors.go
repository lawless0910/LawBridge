package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/lawless0910/LawBridge/internal/sshx"
	"github.com/lawless0910/LawBridge/internal/uplink"
)

// describe explains an error for the person at the terminal.
func describe(err error, t sshx.Target) string {
	var (
		hk  *sshx.HostKeyChangedError
		je  *sshx.JumpError
		ae  *sshx.AuthError
		ge  *uplink.GuardError
		fe  *uplink.ForwardError
		se  *uplink.SudoError
		sc  *uplink.ScriptError
		ope *net.OpError
	)
	switch {
	case errors.As(err, &je):
		return "jump host " + je.Host.String() + ": " + describe(je.Err, je.Host)
	case errors.As(err, &hk):
		return fmt.Sprintf("WARNING: the host key of %s has CHANGED.\n"+
			"The server presented %s %s, which does not match the key recorded at %s.\n"+
			"Someone may be intercepting the connection, or the server was reinstalled.\n"+
			"LawBridge will not connect. If the new key is expected, check it with the\n"+
			"server's administrator and delete the old line(s) from that file.",
			hk.Host, hk.KeyType, hk.Fingerprint, strings.Join(hk.KnownIn, ", "))
	case errors.Is(err, sshx.ErrHostKeyRejected):
		return "the host key of " + t.Host + " was not trusted; nothing was done"
	case errors.Is(err, sshx.ErrCancelled), errors.Is(err, uplink.ErrCancelled), errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.As(err, &ae):
		return "login as " + t.User + " on " + t.Host + " failed: " + ae.Err.Error()
	case errors.Is(err, uplink.ErrNotInstalled):
		return "lawbridge-guard is not installed on " + t.Host + " for " + t.User +
			" (sudo would not run it without a password). Run: lawbridge install " + t.String()
	case errors.As(err, &ge):
		switch ge.Code {
		case "busy":
			return "the server already has an internet session (" + ge.Text + "); only one at a time"
		case "no_systemd":
			return "the server needs systemd 239 or later"
		case "no_firewall":
			return "the server has neither nft nor iptables with owner match, so the proxy port cannot be protected; not starting"
		case "exposed":
			return "sshd on the server exposes forwarded ports beyond 127.0.0.1 (GatewayPorts?); not starting, so the proxy is not reachable from the network"
		case "no_forward":
			return "the guard does not see the forwarded port on the server's 127.0.0.1"
		case "firewall":
			return "the guard could not set up the session's firewall: " + ge.Text
		}
		return "the guard refused (" + ge.Code + "): " + ge.Text
	case errors.As(err, &fe):
		return "the server refused the port forward; check AllowTcpForwarding in /etc/ssh/sshd_config (and SELinux)"
	case errors.As(err, &se):
		switch {
		case se.NotSudoer():
			return t.User + " may not use sudo on " + t.Host
		case se.BadPassword():
			return "wrong sudo password too many times"
		}
		return "sudo refused: " + se.Output
	case errors.As(err, &sc):
		return "the script on the server failed: " + sc.Text
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out waiting for the server"
	case errors.As(err, &ope) && ope.Op == "dial":
		return "cannot reach " + t.Addr() + ": " + ope.Err.Error()
	}
	return err.Error()
}
