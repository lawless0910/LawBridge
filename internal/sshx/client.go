package sshx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Defaults for Config.
const (
	DefaultConnectTimeout = 15 * time.Second
	// DefaultLoginTimeout bounds the whole handshake, including the time the
	// person spends answering prompts. sshd's LoginGraceTime is usually 120s.
	DefaultLoginTimeout = 3 * time.Minute
	DefaultKeepAlive    = 15 * time.Second
	DefaultKeepAliveMax = 3
)

// Config describes one connection.
type Config struct {
	Target   Target
	Auth     AuthOptions
	HostKeys *HostKeys // required
	Prompter Prompter  // may be nil: unknown hosts and passwords are then refused

	ConnectTimeout time.Duration
	LoginTimeout   time.Duration
	KeepAlive      time.Duration
	KeepAliveMax   int
	ClientVersion  string // e.g. "SSH-2.0-LawBridge_0.1"

	// DialContext opens the TCP connection (tests).
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)

	// Jump is the host to connect through (ProxyJump, spec 7.3): the
	// connection to Target is a channel of the connection to Jump, whose
	// own Jump makes a chain. Every host's key is checked the same way.
	// Jump and DialContext are exclusive.
	Jump *Config
}

// Client is an authenticated SSH connection with keepalive running.
type Client struct {
	*ssh.Client
	Target  Target
	HostKey ssh.PublicKey

	jump      *Client // closed with this one
	done      chan struct{}
	closeOnce sync.Once
}

// Dial connects, verifies the host key and logs in. Cancelling ctx aborts
// the connection attempt, including any open prompt.
func Dial(ctx context.Context, cfg Config) (*Client, error) {
	if err := cfg.Target.Validate(); err != nil {
		return nil, err
	}
	if cfg.HostKeys == nil {
		return nil, errors.New("sshx: HostKeys is required")
	}
	for _, path := range cfg.Auth.KeyFiles {
		if err := checkKeyFile(path); err != nil {
			return nil, err
		}
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = DefaultConnectTimeout
	}
	if cfg.LoginTimeout <= 0 {
		cfg.LoginTimeout = DefaultLoginTimeout
	}
	if cfg.KeepAlive <= 0 {
		cfg.KeepAlive = DefaultKeepAlive
	}
	if cfg.KeepAliveMax <= 0 {
		cfg.KeepAliveMax = DefaultKeepAliveMax
	}
	var jump *Client
	if cfg.Jump != nil {
		if cfg.DialContext != nil {
			return nil, errors.New("sshx: Jump and DialContext are exclusive")
		}
		j, err := Dial(ctx, *cfg.Jump)
		if err != nil {
			return nil, &JumpError{Host: cfg.Jump.Target, Err: err}
		}
		jump = j
		cfg.DialContext = j.DialContext
	}
	ok := false
	defer func() {
		if !ok && jump != nil {
			jump.Close()
		}
	}()
	if cfg.DialContext == nil {
		cfg.DialContext = (&net.Dialer{KeepAlive: 30 * time.Second}).DialContext
	}
	addr := cfg.Target.Addr()

	dctx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	conn, err := cfg.DialContext(dctx, "tcp", addr)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("connect %s: %w", addr, err)
	}

	lctx, lcancel := context.WithTimeout(ctx, cfg.LoginTimeout)
	defer lcancel()
	_ = conn.SetDeadline(time.Now().Add(cfg.LoginTimeout))
	stop := context.AfterFunc(lctx, func() { conn.Close() })
	defer stop()

	check, err := cfg.HostKeys.Callback(lctx, cfg.Prompter)
	if err != nil {
		conn.Close()
		return nil, err
	}
	var hostKey ssh.PublicKey
	methods, cleanup := authMethods(lctx, cfg.Auth, cfg.Target, cfg.Prompter)
	defer cleanup()

	sc := &ssh.ClientConfig{
		User: cfg.Target.User,
		Auth: methods,
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			if err := check(hostname, remote, key); err != nil {
				return err
			}
			hostKey = key
			return nil
		},
		HostKeyAlgorithms: cfg.HostKeys.Algorithms(addr),
		ClientVersion:     cfg.ClientVersion,
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, sc)
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if lctx.Err() != nil {
			return nil, fmt.Errorf("login timed out after %v: %w", cfg.LoginTimeout, lctx.Err())
		}
		if isAuthFailure(err) {
			return nil, &AuthError{Err: err}
		}
		return nil, err
	}
	if !stop() {
		// The login context ended right as the handshake finished and the
		// connection is being closed under us.
		c.Close()
		return nil, lctx.Err()
	}
	_ = conn.SetDeadline(time.Time{})

	client := &Client{
		Client:  ssh.NewClient(c, chans, reqs),
		Target:  cfg.Target,
		HostKey: hostKey,
		jump:    jump,
		done:    make(chan struct{}),
	}
	go client.keepalive(cfg.KeepAlive, cfg.KeepAliveMax)
	ok = true
	return client, nil
}

// JumpError is a failure to reach a jump host; Err says why (it may be a
// *HostKeyChangedError, an *AuthError, ...).
type JumpError struct {
	Host Target
	Err  error
}

func (e *JumpError) Error() string { return "jump host " + e.Host.String() + ": " + e.Err.Error() }
func (e *JumpError) Unwrap() error { return e.Err }

// keepalive sends keepalive@openssh.com every interval and closes the
// connection after max consecutive unanswered probes (spec 7.3).
func (c *Client) keepalive(interval time.Duration, max int) {
	t := time.NewTicker(interval)
	defer t.Stop()
	misses := 0
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
		}
		res := make(chan error, 1)
		go func() {
			_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
			res <- err
		}()
		select {
		case err := <-res:
			if err != nil {
				c.Close()
				return
			}
			misses = 0
		case <-time.After(interval):
			misses++
			if misses >= max {
				c.Close()
				return
			}
		case <-c.done:
			return
		}
	}
}

// Close closes the connection and stops keepalive. Safe to call repeatedly.
func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.done)
		err = c.Client.Close()
		if c.jump != nil {
			c.jump.Close()
		}
	})
	return err
}

// Done is closed when Close has been called (including by keepalive).
func (c *Client) Done() <-chan struct{} { return c.done }
