package dbus

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Message types.
const (
	TypeMethodCall   = 1
	TypeMethodReturn = 2
	TypeError        = 3
	TypeSignal       = 4
)

// FlagNoReplyExpected marks a method call whose caller does not want a reply.
const FlagNoReplyExpected = 0x1

// maxMessage caps one message. The specification allows 128 MiB; a
// notification with an image hint is a few megabytes at most.
const maxMessage = 32 << 20

// Message is one D-Bus message.
type Message struct {
	Type        byte
	Flags       byte
	Serial      uint32
	Path        ObjectPath
	Interface   string
	Member      string
	ErrorName   string
	ReplySerial uint32
	Destination string
	Sender      string
	Signature   Signature
	Body        []any
}

// Marshal encodes the message, little-endian.
func (m *Message) Marshal() ([]byte, error) {
	order := binary.LittleEndian
	body, err := Encode(order, string(m.Signature), m.Body...)
	if err != nil {
		return nil, err
	}
	var fields []any
	add := func(code byte, sig Signature, v any) {
		fields = append(fields, []any{code, Variant{Sig: sig, Value: v}})
	}
	if m.Path != "" {
		add(1, "o", m.Path)
	}
	if m.Interface != "" {
		add(2, "s", m.Interface)
	}
	if m.Member != "" {
		add(3, "s", m.Member)
	}
	if m.ErrorName != "" {
		add(4, "s", m.ErrorName)
	}
	if m.ReplySerial != 0 {
		add(5, "u", m.ReplySerial)
	}
	if m.Destination != "" {
		add(6, "s", m.Destination)
	}
	if m.Signature != "" {
		add(8, "g", m.Signature)
	}
	e := &encoder{order: order}
	e.buf = append(e.buf, 'l', m.Type, m.Flags, 1)
	e.u32(uint32(len(body)))
	e.u32(m.Serial)
	if fields == nil {
		fields = []any{}
	}
	if err := e.encode("a(yv)", fields); err != nil {
		return nil, err
	}
	e.align(8)
	return append(e.buf, body...), nil
}

// ReadMessage reads one message in either byte order.
func ReadMessage(r io.Reader) (*Message, error) {
	var fixed [16]byte
	if _, err := io.ReadFull(r, fixed[:]); err != nil {
		return nil, err
	}
	var order binary.ByteOrder
	switch fixed[0] {
	case 'l':
		order = binary.LittleEndian
	case 'B':
		order = binary.BigEndian
	default:
		return nil, fmt.Errorf("bad endianness byte %#x", fixed[0])
	}
	if fixed[3] != 1 {
		return nil, fmt.Errorf("unsupported protocol version %d", fixed[3])
	}
	bodyLen := order.Uint32(fixed[4:])
	fieldsLen := order.Uint32(fixed[12:])
	headerLen := 16 + int(fieldsLen)
	padded := (headerLen + 7) &^ 7
	if fieldsLen > maxMessage || bodyLen > maxMessage || padded+int(bodyLen) > maxMessage {
		return nil, errors.New("message too large")
	}
	buf := make([]byte, padded+int(bodyLen))
	copy(buf, fixed[:])
	if _, err := io.ReadFull(r, buf[16:]); err != nil {
		return nil, err
	}
	m := &Message{Type: fixed[1], Flags: fixed[2], Serial: order.Uint32(fixed[8:])}
	d := &decoder{b: buf[:headerLen], off: 12, order: order}
	v, err := d.decode("a(yv)")
	if err != nil {
		return nil, fmt.Errorf("header: %w", err)
	}
	for _, f := range v.([]any) {
		st := f.([]any)
		code := st[0].(byte)
		val := st[1].(Variant).Value
		switch code {
		case 1:
			m.Path, _ = val.(ObjectPath)
		case 2:
			m.Interface, _ = val.(string)
		case 3:
			m.Member, _ = val.(string)
		case 4:
			m.ErrorName, _ = val.(string)
		case 5:
			m.ReplySerial, _ = val.(uint32)
		case 6:
			m.Destination, _ = val.(string)
		case 7:
			m.Sender, _ = val.(string)
		case 8:
			m.Signature, _ = val.(Signature)
		}
	}
	if m.Body, err = Decode(order, string(m.Signature), buf[padded:]); err != nil {
		return nil, fmt.Errorf("body of %s: %w", m.Member, err)
	}
	return m, nil
}

// Conn is an authenticated connection to a bus.
type Conn struct {
	c      net.Conn
	r      *bufio.Reader
	wmu    sync.Mutex
	serial uint32
	// pending holds messages that arrived while call waited for a reply.
	pending []*Message
	// Name is the unique name the bus assigned in Hello.
	Name string
}

// SessionBusAddress is $DBUS_SESSION_BUS_ADDRESS, or the systemd default
// unix:path=$XDG_RUNTIME_DIR/bus.
func SessionBusAddress() string {
	if a := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); a != "" {
		return a
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = fmt.Sprintf("/run/user/%d", os.Getuid())
	}
	return "unix:path=" + dir + "/bus"
}

// Dial connects to the first usable unix: address in a D-Bus address list,
// authenticates as uid and says Hello.
func Dial(address string, uid int) (*Conn, error) {
	var lastErr error = fmt.Errorf("no unix transport in bus address %q", address)
	for _, a := range strings.Split(address, ";") {
		path, ok := unixPath(a)
		if !ok {
			continue
		}
		c, err := net.DialTimeout("unix", path, 5*time.Second)
		if err != nil {
			lastErr = err
			continue
		}
		conn, err := New(c, uid)
		if err != nil {
			_ = c.Close()
			lastErr = err
			continue
		}
		return conn, nil
	}
	return nil, lastErr
}

// unixPath reads unix:path=... or unix:abstract=... (the latter as a Linux
// abstract socket name, which Go spells with a leading @).
func unixPath(a string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(a), "unix:")
	if !ok {
		return "", false
	}
	for _, kv := range strings.Split(rest, ",") {
		k, v, _ := strings.Cut(kv, "=")
		v = unescape(v)
		switch k {
		case "path":
			return v, true
		case "abstract":
			return "@" + v, true
		}
	}
	return "", false
}

// unescape undoes the %xx escaping of address values.
func unescape(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if b, err := hex.DecodeString(s[i+1 : i+3]); err == nil {
				sb.WriteByte(b[0])
				i += 2
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// New authenticates over an open stream with SASL EXTERNAL and says Hello.
func New(c net.Conn, uid int) (*Conn, error) {
	conn := &Conn{c: c, r: bufio.NewReader(c)}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	defer func() { _ = c.SetDeadline(time.Time{}) }()
	id := hex.EncodeToString([]byte(strconv.Itoa(uid)))
	if _, err := io.WriteString(c, "\x00AUTH EXTERNAL "+id+"\r\n"); err != nil {
		return nil, err
	}
	line, err := conn.r.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("bus authentication: %w", err)
	}
	if !strings.HasPrefix(line, "OK ") {
		return nil, fmt.Errorf("bus refused authentication: %s", strings.TrimSpace(line))
	}
	if _, err := io.WriteString(c, "BEGIN\r\n"); err != nil {
		return nil, err
	}
	reply, err := conn.call(&Message{
		Type:        TypeMethodCall,
		Path:        "/org/freedesktop/DBus",
		Interface:   "org.freedesktop.DBus",
		Member:      "Hello",
		Destination: "org.freedesktop.DBus",
	})
	if err != nil {
		return nil, fmt.Errorf("saying Hello to the bus: %w", err)
	}
	if len(reply.Body) != 1 {
		return nil, errors.New("unexpected reply to Hello")
	}
	conn.Name, _ = reply.Body[0].(string)
	return conn, nil
}

// call sends a method call and reads until its reply, keeping whatever else
// arrives for Read. Only used before the connection is handed to a serving
// loop, so nothing else is reading.
func (c *Conn) call(m *Message) (*Message, error) {
	serial, err := c.Send(m)
	if err != nil {
		return nil, err
	}
	for {
		r, err := ReadMessage(c.r)
		if err != nil {
			return nil, err
		}
		if (r.Type != TypeMethodReturn && r.Type != TypeError) || r.ReplySerial != serial {
			c.pending = append(c.pending, r)
			continue
		}
		if r.Type == TypeError {
			detail := ""
			if len(r.Body) > 0 {
				detail, _ = r.Body[0].(string)
			}
			return nil, fmt.Errorf("%s: %s", r.ErrorName, detail)
		}
		return r, nil
	}
}

// Name request results.
const (
	NamePrimaryOwner = 1
	NameInQueue      = 2
	NameExists       = 3
	NameAlreadyOwner = 4
)

// RequestName asks for a well-known name without queueing behind its owner.
func (c *Conn) RequestName(name string) (uint32, error) {
	r, err := c.call(&Message{
		Type:        TypeMethodCall,
		Path:        "/org/freedesktop/DBus",
		Interface:   "org.freedesktop.DBus",
		Member:      "RequestName",
		Destination: "org.freedesktop.DBus",
		Signature:   "su",
		Body:        []any{name, uint32(4)}, // DBUS_NAME_FLAG_DO_NOT_QUEUE
	})
	if err != nil {
		return 0, err
	}
	if len(r.Body) != 1 {
		return 0, errors.New("unexpected reply to RequestName")
	}
	v, _ := r.Body[0].(uint32)
	return v, nil
}

// Send assigns the next serial and writes the message.
func (c *Conn) Send(m *Message) (uint32, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.serial++
	m.Serial = c.serial
	b, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	_, err = c.c.Write(b)
	return m.Serial, err
}

// Read reads the next message.
func (c *Conn) Read() (*Message, error) {
	if len(c.pending) > 0 {
		m := c.pending[0]
		c.pending = c.pending[1:]
		return m, nil
	}
	return ReadMessage(c.r)
}

// Reply answers a method call, unless its caller asked for no reply.
func (c *Conn) Reply(call *Message, sig Signature, body ...any) error {
	if call.Flags&FlagNoReplyExpected != 0 {
		return nil
	}
	_, err := c.Send(&Message{Type: TypeMethodReturn, ReplySerial: call.Serial, Destination: call.Sender, Signature: sig, Body: body})
	return err
}

// ReplyError answers a method call with a D-Bus error.
func (c *Conn) ReplyError(call *Message, name, text string) error {
	if call.Flags&FlagNoReplyExpected != 0 {
		return nil
	}
	_, err := c.Send(&Message{Type: TypeError, ReplySerial: call.Serial, Destination: call.Sender, ErrorName: name, Signature: "s", Body: []any{text}})
	return err
}

// Signal emits a broadcast signal.
func (c *Conn) Signal(path ObjectPath, iface, member string, sig Signature, body ...any) error {
	_, err := c.Send(&Message{Type: TypeSignal, Path: path, Interface: iface, Member: member, Signature: sig, Body: body})
	return err
}

// Close closes the connection.
func (c *Conn) Close() error { return c.c.Close() }
