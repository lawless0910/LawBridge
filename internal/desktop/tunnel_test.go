package desktop

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/sshtest"
)

// echoServer answers each line with "echo: " and the line.
func echoServer(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					io.WriteString(c, "echo: "+l)
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func talk(t *testing.T, c net.Conn, line string) string {
	t.Helper()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, line+"\n")
	l, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatalf("reading %q: %v", line, err)
	}
	return strings.TrimSuffix(l, "\n")
}

func TestTunnels(t *testing.T) {
	echo := echoServer(t)
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", DirectTCPIP: true})
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("pw")
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	id := st.ID

	// Local forward on a free port.
	lt, err := m.TunnelStart(id, TunnelSpec{Kind: TunnelLocal, Host: " 127.0.0.1 ", HostPort: echo})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(lt.Addr, "127.0.0.1:") || lt.Port == 0 || lt.ID == "" {
		t.Fatalf("listens on %q port %d", lt.Addr, lt.Port)
	}
	c, err := net.Dial("tcp", lt.Addr)
	if err != nil {
		t.Fatal(err)
	}
	if got := talk(t, c, "hello"); got != "echo: hello" {
		t.Fatalf("got %q", got)
	}
	// The count follows the write the client already read.
	waitFor(t, "counts", func() bool {
		list, _ := m.TunnelList(id)
		return len(list) == 1 && list[0].Conns == 1 && list[0].Total == 1 && list[0].Out == 6 && list[0].In == 12
	})

	// The same port again is refused; so are bad tunnels.
	if _, err := m.TunnelStart(id, TunnelSpec{Kind: TunnelSocks, Port: lt.Port}); err == nil || !strings.Contains(err.Error(), strconv.Itoa(lt.Port)) {
		t.Errorf("busy port: %v", err)
	}
	if _, err := m.TunnelStart(id, TunnelSpec{ID: lt.ID, Kind: TunnelSocks}); err == nil {
		t.Error("a running tunnel started twice")
	}
	for _, bad := range []TunnelSpec{
		{Kind: "remote", Port: 0},
		{Kind: TunnelLocal, Host: "-oProxyCommand=x", HostPort: 22},
		{Kind: TunnelLocal, Host: "db", HostPort: 0},
		{Kind: TunnelSocks, Port: 70000},
	} {
		if _, err := m.TunnelStart(id, bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}

	// SOCKS5 with an address and with a name, SOCKS4a with a name.
	sx, err := m.TunnelStart(id, TunnelSpec{ID: "saved1", Kind: TunnelSocks})
	if err != nil || sx.ID != "saved1" {
		t.Fatalf("%v %+v", err, sx)
	}
	for _, host := range []string{"127.0.0.1", "localhost"} {
		s, err := net.Dial("tcp", sx.Addr)
		if err != nil {
			t.Fatal(err)
		}
		s.SetDeadline(time.Now().Add(5 * time.Second))
		s.Write([]byte{5, 1, 0})
		var b [10]byte
		if _, err := io.ReadFull(s, b[:2]); err != nil || b[1] != 0 {
			t.Fatalf("method: %v %v", err, b[:2])
		}
		req := []byte{5, 1, 0}
		if ip := net.ParseIP(host).To4(); ip != nil {
			req = append(append(req, 1), ip...)
		} else {
			req = append(append(req, 3, byte(len(host))), host...)
		}
		req = binary.BigEndian.AppendUint16(req, uint16(echo))
		s.Write(req)
		if _, err := io.ReadFull(s, b[:10]); err != nil || b[1] != 0 {
			t.Fatalf("connect %s: %v %v", host, err, b)
		}
		if got := talk(t, s, "via "+host); got != "echo: via "+host {
			t.Errorf("got %q", got)
		}
		s.Close()
	}
	s4, _ := net.Dial("tcp", sx.Addr)
	s4.SetDeadline(time.Now().Add(5 * time.Second))
	req := binary.BigEndian.AppendUint16([]byte{4, 1}, uint16(echo))
	req = append(append(append(req, 0, 0, 0, 1), "me\x00"...), "localhost\x00"...)
	s4.Write(req)
	var b4 [8]byte
	if _, err := io.ReadFull(s4, b4[:]); err != nil || b4[1] != 0x5a {
		t.Fatalf("socks4a: %v %v", err, b4)
	}
	if got := talk(t, s4, "four"); got != "echo: four" {
		t.Errorf("got %q", got)
	}
	s4.Close()

	// A target the server cannot reach: the client is told, the tunnel
	// keeps the reason.
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	deadPort := dead.Addr().(*net.TCPAddr).Port
	dead.Close()
	s, _ := net.Dial("tcp", sx.Addr)
	s.SetDeadline(time.Now().Add(5 * time.Second))
	s.Write([]byte{5, 1, 0})
	var b [10]byte
	io.ReadFull(s, b[:2])
	s.Write(binary.BigEndian.AppendUint16([]byte{5, 1, 0, 1, 127, 0, 0, 1}, uint16(deadPort)))
	if _, err := io.ReadFull(s, b[:10]); err != nil || b[1] == 0 {
		t.Errorf("refused target answered %v %v", err, b)
	}
	s.Close()
	waitFor(t, "failure noted", func() bool {
		l, _ := m.TunnelList(id)
		return len(l) == 2 && l[1].Failed == 1 && strings.Contains(l[1].LastError, strconv.Itoa(deadPort))
	})

	// Stopping closes the listener and the connections through it.
	if err := m.TunnelStop(id, lt.ID); err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("connection outlived its tunnel")
	}
	if _, err := net.Dial("tcp", lt.Addr); err == nil {
		t.Error("port still open")
	}
	if err := m.TunnelStop(id, lt.ID); err == nil {
		t.Error("stopped twice")
	}

	// Closing the tab ends the rest.
	<-m.close(id)
	if _, err := net.Dial("tcp", sx.Addr); err == nil {
		t.Error("SOCKS port open after the tab closed")
	}
}
