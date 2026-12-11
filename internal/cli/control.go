package cli

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// controlInfo is the run file of a running connect: how "lawbridge stop"
// reaches it. It holds a secret, so it is private to the user (0600); the
// listener is on 127.0.0.1 only.
type controlInfo struct {
	Host    string    `json:"host"` // user@host[:port]
	PID     int       `json:"pid"`
	Port    int       `json:"port"` // on 127.0.0.1
	Secret  string    `json:"secret"`
	Session string    `json:"session"`
	Started time.Time `json:"started"`

	path string
}

// control serves stop requests for one connect.
type control struct {
	info   controlInfo
	ln     net.Listener
	stops  chan chan<- string // a stop request, and where its outcome goes
	closed chan struct{}
	once   sync.Once
}

// runFile is where the run file of a session to host lives.
func runFile(dir, host string) string {
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '@':
			return r
		}
		return '_'
	}, host)
	return filepath.Join(dir, name+".json")
}

func readControl(path string) (controlInfo, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return controlInfo{}, err
	}
	var i controlInfo
	if err := json.Unmarshal(b, &i); err != nil {
		return controlInfo{}, fmt.Errorf("%s: %w", path, err)
	}
	i.path = path
	return i, nil
}

// startControl listens for stop requests and writes the run file.
func startControl(dir, host, session string) (*control, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := runFile(dir, host)
	if old, err := readControl(path); err == nil {
		if _, err := old.send("ping", 2*time.Second); err == nil {
			return nil, fmt.Errorf("another lawbridge connect to %s is running (pid %d)", host, old.PID)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	secret := make([]byte, 32)
	rand.Read(secret)
	c := &control{
		info: controlInfo{
			Host:    host,
			PID:     os.Getpid(),
			Port:    ln.Addr().(*net.TCPAddr).Port,
			Secret:  hex.EncodeToString(secret),
			Session: session,
			Started: time.Now().UTC().Truncate(time.Second),
			path:    path,
		},
		ln:     ln,
		stops:  make(chan chan<- string),
		closed: make(chan struct{}),
	}
	if err := writePrivate(path, c.info); err != nil {
		ln.Close()
		return nil, err
	}
	go c.serve()
	return c, nil
}

// writePrivate writes v as JSON to path, readable by the user only.
func writePrivate(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	// CreateTemp makes the file 0600. (Windows ignores the mode; the data
	// folder in the user's profile is private to the user there.)
	tmp, err := os.CreateTemp(filepath.Dir(path), ".run-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (c *control) serve() {
	for {
		conn, err := c.ln.Accept()
		if err != nil {
			return
		}
		go c.handle(conn)
	}
}

// handle answers one request: "<secret> ping" or "<secret> stop".
func (c *control) handle(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return
	}
	secret, cmd, _ := strings.Cut(strings.TrimSpace(line), " ")
	if subtle.ConstantTimeCompare([]byte(secret), []byte(c.info.Secret)) != 1 {
		fmt.Fprintln(conn, "denied")
		return
	}
	switch cmd {
	case "ping":
		fmt.Fprintln(conn, "pong "+c.info.Session)
	case "stop":
		reply := make(chan string, 1)
		select {
		case c.stops <- reply:
		case <-c.closed:
			fmt.Fprintln(conn, "ended")
			return
		}
		conn.SetDeadline(time.Now().Add(stopWait + 10*time.Second))
		select {
		case r := <-reply:
			fmt.Fprintln(conn, r)
		case <-c.closed:
			fmt.Fprintln(conn, "ended")
		}
	default:
		fmt.Fprintln(conn, "unknown")
	}
}

// close stops listening and removes the run file, unless another connect
// has written its own there since.
func (c *control) close() {
	c.once.Do(func() {
		close(c.closed)
		c.ln.Close()
		if cur, err := readControl(c.info.path); err == nil && cur.Secret == c.info.Secret {
			os.Remove(c.info.path)
		}
	})
}

// send sends a request to the connect behind a run file and returns its
// answer.
func (i controlInfo) send(cmd string, timeout time.Duration) (string, error) {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(i.Port)), 2*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(timeout))
	if _, err := fmt.Fprintf(conn, "%s %s\n", i.Secret, cmd); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return "", err
	}
	line = strings.TrimSpace(line)
	if line == "denied" || line == "unknown" {
		return "", errors.New("the running connect refused the request")
	}
	return line, nil
}
