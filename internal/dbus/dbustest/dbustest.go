// Package dbustest is a fake session bus for tests: it answers the
// authentication handshake, Hello and RequestName, and plays the client for
// everything else.
package dbustest

import (
	"bufio"
	"net"
	"sync"

	"github.com/wslkit/wslkit/internal/dbus"
)

// Bus is the bus end of a net.Pipe.
type Bus struct {
	c net.Conn
	r *bufio.Reader
	// Auth is the client's first line.
	Auth string
	// Got receives every message that is not addressed to the bus itself.
	Got chan *dbus.Message
	// NameReply is RequestName's answer.
	NameReply uint32

	mu     sync.Mutex
	serial uint32
}

// New returns the bus and the client end to hand to dbus.New.
func New() (*Bus, net.Conn) {
	a, b := net.Pipe()
	bus := &Bus{c: b, r: bufio.NewReader(b), Got: make(chan *dbus.Message, 64), NameReply: dbus.NamePrimaryOwner}
	go bus.serve()
	return bus, a
}

func (b *Bus) serve() {
	defer close(b.Got)
	line, err := b.r.ReadString('\n')
	if err != nil {
		return
	}
	b.Auth = line
	if _, err := b.c.Write([]byte("OK 0123456789abcdef0123456789abcdef\r\n")); err != nil {
		return
	}
	if _, err := b.r.ReadString('\n'); err != nil {
		return
	}
	for {
		m, err := dbus.ReadMessage(b.r)
		if err != nil {
			return
		}
		switch {
		case m.Destination == "org.freedesktop.DBus" && m.Member == "Hello":
			_ = b.Send(&dbus.Message{Type: dbus.TypeMethodReturn, ReplySerial: m.Serial, Signature: "s", Body: []any{":1.42"}})
		case m.Destination == "org.freedesktop.DBus" && m.Member == "RequestName":
			_ = b.Send(&dbus.Message{Type: dbus.TypeMethodReturn, ReplySerial: m.Serial, Signature: "u", Body: []any{b.NameReply}})
		default:
			b.Got <- m
		}
	}
}

// Send writes a message to the client, assigning the next serial.
func (b *Bus) Send(m *dbus.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.serial++
	m.Serial = b.serial
	raw, err := m.Marshal()
	if err != nil {
		return err
	}
	_, err = b.c.Write(raw)
	return err
}

// Call sends a method call from ":1.7" to the client and returns its serial.
func (b *Bus) Call(dest, iface, member string, sig dbus.Signature, body ...any) (uint32, error) {
	m := &dbus.Message{Type: dbus.TypeMethodCall, Path: "/org/freedesktop/Notifications", Interface: iface, Member: member,
		Destination: dest, Sender: ":1.7", Signature: sig, Body: body}
	err := b.Send(m)
	return m.Serial, err
}

// Close ends the connection.
func (b *Bus) Close() error { return b.c.Close() }
