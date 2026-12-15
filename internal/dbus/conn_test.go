package dbus_test

import (
	"testing"

	"github.com/wslkit/wslkit/internal/dbus"
	"github.com/wslkit/wslkit/internal/dbus/dbustest"
)

func TestConnHandshake(t *testing.T) {
	bus, c := dbustest.New()
	conn, err := dbus.New(c, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if conn.Name != ":1.42" {
		t.Errorf("unique name = %q", conn.Name)
	}
	// "1000" in hex, after the NUL byte the specification requires first.
	if bus.Auth != "\x00AUTH EXTERNAL 31303030\r\n" {
		t.Errorf("auth line = %q", bus.Auth)
	}
	r, err := conn.RequestName("org.example")
	if err != nil || r != dbus.NamePrimaryOwner {
		t.Fatalf("RequestName = %d, %v", r, err)
	}
}
