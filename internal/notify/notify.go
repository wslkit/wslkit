// Package notify serves org.freedesktop.Notifications on a distribution's
// session bus and turns each notification into a Windows toast.
//
// The guest half (Server) runs as the user, started by D-Bus activation from
// the service file the sock preset installs. It sends each notification as
// one JSON line to the preset's AF_UNIX socket, which the wslkit agent relays
// to the Windows daemon's toast: target. The Windows half (Serve) reads those
// lines and shows them. Everything here is pure Go; the WinRT call lives in
// internal/winapi/toast.
package notify

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wslkit/wslkit/internal/dbus"
)

// Well-known names from the Desktop Notifications Specification 1.2.
const (
	BusName   = "org.freedesktop.Notifications"
	Path      = dbus.ObjectPath("/org/freedesktop/Notifications")
	Interface = "org.freedesktop.Notifications"
)

// ServiceFile is the D-Bus activation file the preset installs. /usr/local
// comes before /usr in the session bus's service directories, and a package
// never writes there.
const ServiceFile = "/usr/local/share/dbus-1/services/org.freedesktop.Notifications.service"

// ServiceFileBody starts the guest half when a client first calls the name.
func ServiceFileBody(agent string) string {
	return "# Managed by wslkit (wslkit sock enable notify); removed by wslkit sock disable notify.\n" +
		"[D-BUS Service]\n" +
		"Name=" + BusName + "\n" +
		"Exec=" + agent + " notify\n"
}

// Urgency levels from the specification's "urgency" hint.
const (
	UrgencyLow      = 0
	UrgencyNormal   = 1
	UrgencyCritical = 2
)

// Notification is what crosses to Windows: text only. Icons and image hints
// stay in the guest; their paths mean nothing on Windows.
type Notification struct {
	ID      uint32 `json:"id"`
	App     string `json:"app,omitempty"`
	Summary string `json:"summary"`
	Body    string `json:"body,omitempty"`
	Urgency byte   `json:"urgency"`
}

// Limits on what crosses: a toast shows a few lines, and a misbehaving client
// should not push megabytes through the relay.
const (
	maxSummary = 256
	maxBody    = 2048
	maxLine    = 16 << 10
)

// Reasons for NotificationClosed.
const (
	closedExpired = 1
	closedByCall  = 3
)

// defaultExpire is used when a client asks for the server's default (-1).
const defaultExpire = 5 * time.Second

// Server is the guest half: it owns the bus name and forwards notifications.
type Server struct {
	Conn *dbus.Conn
	// Forward delivers one notification to Windows.
	Forward func(context.Context, Notification) error
	Version string
	Logf    func(format string, args ...any)

	mu     sync.Mutex
	next   uint32
	timers map[uint32]*time.Timer
}

// ErrNameTaken means another notification daemon owns the name.
var ErrNameTaken = errors.New("another notification daemon owns " + BusName)

// Run claims the name and serves calls until the connection ends or ctx is
// cancelled.
func (s *Server) Run(ctx context.Context) error {
	r, err := s.Conn.RequestName(BusName)
	if err != nil {
		return err
	}
	if r != dbus.NamePrimaryOwner && r != dbus.NameAlreadyOwner {
		return ErrNameTaken
	}
	go func() {
		<-ctx.Done()
		_ = s.Conn.Close()
	}()
	for {
		m, err := s.Conn.Read()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if m.Type == dbus.TypeMethodCall {
			s.handle(ctx, m)
		}
	}
}

func (s *Server) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

const introspection = `<!DOCTYPE node PUBLIC "-//freedesktop//DTD D-BUS Object Introspection 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/introspect.dtd">
<node>
  <interface name="org.freedesktop.Notifications">
    <method name="GetCapabilities"><arg direction="out" type="as"/></method>
    <method name="Notify">
      <arg direction="in" type="s" name="app_name"/>
      <arg direction="in" type="u" name="replaces_id"/>
      <arg direction="in" type="s" name="app_icon"/>
      <arg direction="in" type="s" name="summary"/>
      <arg direction="in" type="s" name="body"/>
      <arg direction="in" type="as" name="actions"/>
      <arg direction="in" type="a{sv}" name="hints"/>
      <arg direction="in" type="i" name="expire_timeout"/>
      <arg direction="out" type="u"/>
    </method>
    <method name="CloseNotification"><arg direction="in" type="u" name="id"/></method>
    <method name="GetServerInformation">
      <arg direction="out" type="s" name="name"/>
      <arg direction="out" type="s" name="vendor"/>
      <arg direction="out" type="s" name="version"/>
      <arg direction="out" type="s" name="spec_version"/>
    </method>
    <signal name="NotificationClosed"><arg type="u" name="id"/><arg type="u" name="reason"/></signal>
    <signal name="ActionInvoked"><arg type="u" name="id"/><arg type="s" name="action_key"/></signal>
  </interface>
  <interface name="org.freedesktop.DBus.Introspectable">
    <method name="Introspect"><arg direction="out" type="s"/></method>
  </interface>
  <interface name="org.freedesktop.DBus.Peer">
    <method name="Ping"/>
  </interface>
</node>
`

func (s *Server) handle(ctx context.Context, m *dbus.Message) {
	var err error
	switch {
	case m.Member == "Ping" && (m.Interface == "" || m.Interface == "org.freedesktop.DBus.Peer"):
		err = s.Conn.Reply(m, "")
	case m.Member == "Introspect" && (m.Interface == "" || m.Interface == "org.freedesktop.DBus.Introspectable"):
		err = s.Conn.Reply(m, "s", introspection)
	case m.Interface != "" && m.Interface != Interface:
		err = s.Conn.ReplyError(m, "org.freedesktop.DBus.Error.UnknownInterface", "no interface "+m.Interface)
	case m.Member == "GetCapabilities":
		// Plain body text only: no markup, actions, icons or sounds reach the toast.
		err = s.Conn.Reply(m, "as", []string{"body"})
	case m.Member == "GetServerInformation":
		err = s.Conn.Reply(m, "ssss", "wslkit", "wslkit", s.Version, "1.2")
	case m.Member == "Notify":
		err = s.notify(ctx, m)
	case m.Member == "CloseNotification":
		id, ok := arg[uint32](m, 0, "u")
		if !ok {
			err = s.Conn.ReplyError(m, "org.freedesktop.DBus.Error.InvalidArgs", "CloseNotification takes (u)")
			break
		}
		err = s.Conn.Reply(m, "")
		s.closed(id, closedByCall)
	default:
		err = s.Conn.ReplyError(m, "org.freedesktop.DBus.Error.UnknownMethod", "no method "+m.Member)
	}
	if err != nil {
		s.logf("reply to %s: %v", m.Member, err)
	}
}

// arg reads argument i of a call whose signature must be sig.
func arg[T any](m *dbus.Message, i int, sig dbus.Signature) (T, bool) {
	var zero T
	if m.Signature != sig || i >= len(m.Body) {
		return zero, false
	}
	v, ok := m.Body[i].(T)
	return v, ok
}

func (s *Server) notify(ctx context.Context, m *dbus.Message) error {
	const sig = "susssasa{sv}i"
	if m.Signature != sig {
		return s.Conn.ReplyError(m, "org.freedesktop.DBus.Error.InvalidArgs", "Notify takes ("+sig+")")
	}
	app, _ := m.Body[0].(string)
	replaces, _ := m.Body[1].(uint32)
	summary, _ := m.Body[3].(string)
	body, _ := m.Body[4].(string)
	hints, _ := m.Body[6].(map[string]any)
	expire, _ := m.Body[7].(int32)

	n := Notification{App: app, Summary: summary, Body: body, Urgency: UrgencyNormal}
	if v, ok := hints["urgency"].(dbus.Variant); ok {
		if u, ok := v.Value.(byte); ok && u <= UrgencyCritical {
			n.Urgency = u
		}
	}
	s.mu.Lock()
	if replaces != 0 {
		n.ID = replaces
	} else {
		s.next++
		if s.next == 0 {
			s.next = 1
		}
		n.ID = s.next
	}
	s.mu.Unlock()

	fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.Forward(fctx, n.Clean()); err != nil {
		s.logf("notification %d: %v", n.ID, err)
		return s.Conn.ReplyError(m, "org.freedesktop.Notifications.Error.Failed", "wslkit could not show the notification on Windows: "+err.Error())
	}
	if err := s.Conn.Reply(m, "u", n.ID); err != nil {
		return err
	}
	// Tell waiting clients (notify-send --wait) when it is gone. Windows keeps
	// the toast in the notification centre; this is when it leaves the screen.
	d := defaultExpire
	if expire > 0 {
		d = time.Duration(expire) * time.Millisecond
	}
	if expire != 0 {
		s.schedule(n.ID, d)
	}
	return nil
}

func (s *Server) schedule(id uint32, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timers == nil {
		s.timers = map[uint32]*time.Timer{}
	}
	if t, ok := s.timers[id]; ok {
		t.Stop()
	}
	s.timers[id] = time.AfterFunc(d, func() { s.closed(id, closedExpired) })
}

// closed emits NotificationClosed once per shown notification.
func (s *Server) closed(id, reason uint32) {
	s.mu.Lock()
	t, ok := s.timers[id]
	if ok {
		t.Stop()
		delete(s.timers, id)
	}
	s.mu.Unlock()
	if !ok && reason == closedExpired {
		return
	}
	if err := s.Conn.Signal(Path, Interface, "NotificationClosed", "uu", id, reason); err != nil {
		s.logf("NotificationClosed %d: %v", id, err)
	}
}

var markup = regexp.MustCompile(`(?i)</?(b|i|u|a|img)(\s[^>]*)?/?>`)

// Clean strips the markup some clients send even though the server does not
// advertise body-markup, and caps the text.
func (n Notification) Clean() Notification {
	if markup.MatchString(n.Body) {
		n.Body = html.UnescapeString(markup.ReplaceAllString(n.Body, ""))
	}
	n.Summary = truncate(strings.TrimSpace(n.Summary), maxSummary)
	n.Body = truncate(strings.TrimSpace(n.Body), maxBody)
	n.App = truncate(strings.TrimSpace(n.App), maxSummary)
	return n
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// Cut on a rune boundary.
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}

// DialForward returns a Forward that sends each notification over a new
// connection to the preset's guest socket and waits for Windows to answer.
func DialForward(socket string) func(context.Context, Notification) error {
	return func(ctx context.Context, n Notification) error {
		var d net.Dialer
		c, err := d.DialContext(ctx, "unix", socket)
		if err != nil {
			return fmt.Errorf("%s: %w (is wslkit-agent running?)", socket, err)
		}
		defer func() { _ = c.Close() }()
		if dl, ok := ctx.Deadline(); ok {
			_ = c.SetDeadline(dl)
		}
		if err := Exchange(c, n); err != nil {
			if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, errClosed) {
				// The agent drops the connection when the Windows daemon refuses
				// the target or is not connected.
				return errors.New("the Windows side did not take it: check `wslkit agent status` and `wslkit sock status -d <distro>` on Windows")
			}
			return err
		}
		return nil
	}
}

var errClosed = errors.New("the Windows side closed the connection")

// Exchange writes one notification and reads the answer.
func Exchange(rw io.ReadWriter, n Notification) error {
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	if _, err := rw.Write(append(b, '\n')); err != nil {
		return err
	}
	line, err := bufio.NewReader(io.LimitReader(rw, maxLine)).ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) {
			return errClosed
		}
		return err
	}
	line = strings.TrimSpace(line)
	if line == "ok" {
		return nil
	}
	return errors.New(strings.TrimPrefix(line, "error: "))
}

// Serve is the Windows half: it reads notification lines from one relayed
// stream, shows each, and answers "ok" or "error: ...".
func Serve(rw io.ReadWriter, distro string, show func(Notification, string) error) error {
	r := bufio.NewReaderSize(rw, 4096)
	for {
		line, err := readLine(r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var n Notification
		reply := "ok"
		if err := json.Unmarshal(line, &n); err != nil {
			reply = "error: malformed notification"
		} else if err := show(n.Clean(), distro); err != nil {
			reply = "error: " + err.Error()
		}
		if _, err := io.WriteString(rw, reply+"\n"); err != nil {
			return err
		}
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var out []byte
	for {
		chunk, err := r.ReadSlice('\n')
		out = append(out, chunk...)
		if len(out) > maxLine {
			return nil, errors.New("notification too large")
		}
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) && len(out) > 0 {
				return out, nil
			}
			return nil, err
		}
	}
}

// ToastXML renders a notification as a toast: the summary as the title, the
// body below it, and the distribution and application as the attribution.
// Low urgency is silent; critical stays on screen longer.
func ToastXML(n Notification, distro string) string {
	esc := func(s string) string {
		var sb strings.Builder
		xmlEscape(&sb, s)
		return sb.String()
	}
	title := n.Summary
	if title == "" {
		title = n.App
	}
	attribution := distro
	if n.App != "" && n.App != title {
		if attribution != "" {
			attribution += " · "
		}
		attribution += n.App
	}
	var sb strings.Builder
	sb.WriteString("<toast")
	if n.Urgency == UrgencyCritical {
		sb.WriteString(` duration="long"`)
	}
	sb.WriteString(`><visual><binding template="ToastGeneric"><text hint-maxLines="2">`)
	sb.WriteString(esc(title))
	sb.WriteString("</text>")
	if n.Body != "" {
		sb.WriteString("<text>" + esc(n.Body) + "</text>")
	}
	if attribution != "" {
		sb.WriteString(`<text placement="attribution">` + esc(attribution) + "</text>")
	}
	sb.WriteString("</binding></visual>")
	if n.Urgency == UrgencyLow {
		sb.WriteString(`<audio silent="true"/>`)
	}
	sb.WriteString("</toast>")
	return sb.String()
}

// xmlEscape escapes text for an XML element and drops characters XML 1.0
// cannot carry, which would make LoadXml fail.
func xmlEscape(sb *strings.Builder, s string) {
	for _, r := range s {
		switch {
		case r == '<':
			sb.WriteString("&lt;")
		case r == '>':
			sb.WriteString("&gt;")
		case r == '&':
			sb.WriteString("&amp;")
		case r == '"':
			sb.WriteString("&quot;")
		case r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || r >= 0x10000:
			sb.WriteRune(r)
		}
	}
}
