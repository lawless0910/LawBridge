package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTunnels(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tunnels.json")
	s := NewTunnels(p)

	list, err := s.List("s1")
	if err != nil || len(list) != 0 || list == nil {
		t.Fatalf("empty store: %v %v", list, err)
	}
	db, err := s.Save(Tunnel{SessionID: "s1", Name: " db ", Kind: TunnelLocal, Port: 15432, Host: " 10.0.0.5 ", HostPort: 5432, Auto: true})
	if err != nil || db.ID == "" || db.Name != "db" || db.Host != "10.0.0.5" {
		t.Fatalf("%+v %v", db, err)
	}
	sx, err := s.Save(Tunnel{SessionID: "s1", Kind: TunnelSocks, Port: 1080})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(Tunnel{SessionID: "s2", Kind: TunnelSocks, Port: 1080}); err != nil {
		t.Fatalf("same port on another server: %v", err)
	}
	if _, err := s.Save(Tunnel{SessionID: "s1", Kind: TunnelSocks, Port: 15432}); err == nil {
		t.Error("two tunnels of a server on one port")
	}
	list, _ = s.List("s1")
	if len(list) != 2 || list[0].ID != sx.ID || list[1].ID != db.ID {
		t.Fatalf("by port: %+v", list)
	}

	db.HostPort = 5433
	if got, err := s.Save(db); err != nil || got.HostPort != 5433 {
		t.Fatalf("update: %+v %v", got, err)
	}
	moved := db
	moved.SessionID = "s2"
	if _, err := s.Save(moved); err == nil {
		t.Error("moved to another server")
	}
	if _, err := s.Save(Tunnel{ID: "nope", SessionID: "s1", Kind: TunnelSocks, Port: 9}); err != ErrTunnelNotFound {
		t.Errorf("unknown id: %v", err)
	}

	for _, bad := range []Tunnel{
		{Kind: TunnelSocks, Port: 1080},                                // no server
		{SessionID: "s1", Kind: "remote", Port: 2000},                  // -R is not offered
		{SessionID: "s1", Kind: TunnelSocks, Port: 0},                  // port
		{SessionID: "s1", Kind: TunnelSocks, Port: 70000},              // port
		{SessionID: "s1", Kind: TunnelSocks, Port: 2001, Host: "x"},    // socks has no target
		{SessionID: "s1", Kind: TunnelLocal, Port: 2002, Host: "db"},   // no target port
		{SessionID: "s1", Kind: TunnelLocal, Port: 2003, HostPort: 22}, // no target host
		{SessionID: "s1", Kind: TunnelLocal, Port: 2004, Host: "-oProxyCommand=x", HostPort: 22},
		{SessionID: "s1", Kind: TunnelLocal, Port: 2005, Host: "a b", HostPort: 22},
	} {
		if _, err := s.Save(bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}

	if err := s.Delete(sx.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(sx.ID); err != ErrTunnelNotFound {
		t.Errorf("delete twice: %v", err)
	}
	if err := s.DeleteSession("s1"); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.List("s1"); len(list) != 0 {
		t.Errorf("left: %+v", list)
	}
	if list, _ := s.List("s2"); len(list) != 1 {
		t.Errorf("other server's tunnel gone: %+v", list)
	}

	os.WriteFile(p, []byte("{bad"), 0o600)
	if _, err := s.Save(Tunnel{SessionID: "s1", Kind: TunnelSocks, Port: 1}); err == nil {
		t.Error("overwrote a file it cannot read")
	}
}
