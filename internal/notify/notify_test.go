package notify

import (
	"context"
	"errors"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wslkit/wslkit/internal/dbus"
	"github.com/wslkit/wslkit/internal/dbus/dbustest"
)

type harness struct {
	bus  *dbustest.Bus
	mu   sync.Mutex
	sent []Notification
	fail error
	done chan error
}

func start(t *testing.T) *harness {
	t.Helper()
	bus, c := dbustest.New()
	conn, err := dbus.New(c, 1000)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{bus: bus, done: make(chan error, 1)}
	s := &Server{Conn: conn, Version: "test", Forward: func(_ context.Context, n Notification) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.fail != nil {
			return h.fail
		}
		h.sent = append(h.sent, n)
		return nil
	}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { h.done <- s.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = bus.Close()
		if err := <-h.done; err != nil {
			t.Errorf("Run after cancel: %v", err)
		}
	})
	return h
}

// next returns the next message from the server, skipping nothing.
func (h *harness) next(t *testing.T) *dbus.Message {
	t.Helper()
	select {
	case m, ok := <-h.bus.Got:
		if !ok {
			t.Fatal("connection closed")
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no message from the server")
	}
	return nil
}

func (h *harness) call(t *testing.T, member string, sig dbus.Signature, body ...any) *dbus.Message {
	t.Helper()
	serial, err := h.bus.Call(BusName, Interface, member, sig, body...)
	if err != nil {
		t.Fatal(err)
	}
	for {
		m := h.next(t)
		if m.ReplySerial == serial {
			return m
		}
	}
}

func notifyArgs(app string, replaces uint32, summary, body string, hints map[string]dbus.Variant, expire int32) []any {
	if hints == nil {
		hints = map[string]dbus.Variant{}
	}
	return []any{app, replaces, "dialog-information", summary, body, []string{}, hints, expire}
}

const notifySig = "susssasa{sv}i"

func TestNotifyForwardsAndReturnsAnID(t *testing.T) {
	h := start(t)
	r := h.call(t, "Notify", notifySig, notifyArgs("make", 0, "Build done", "<b>all</b> tests &amp; lint passed", map[string]dbus.Variant{"urgency": {Sig: "y", Value: byte(0)}}, 0)...)
	if r.Type != dbus.TypeMethodReturn || !reflect.DeepEqual(r.Body, []any{uint32(1)}) {
		t.Fatalf("reply = %+v", r)
	}
	r = h.call(t, "Notify", notifySig, notifyArgs("make", 0, "Second", "", nil, 0)...)
	if !reflect.DeepEqual(r.Body, []any{uint32(2)}) {
		t.Fatalf("second id = %v", r.Body)
	}
	// replaces_id keeps the id, so the Windows toast with that tag is replaced.
	r = h.call(t, "Notify", notifySig, notifyArgs("make", 1, "Build done again", "", nil, 0)...)
	if !reflect.DeepEqual(r.Body, []any{uint32(1)}) {
		t.Fatalf("replacing id = %v", r.Body)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	want := Notification{ID: 1, App: "make", Summary: "Build done", Body: "all tests & lint passed", Urgency: UrgencyLow}
	if len(h.sent) != 3 || h.sent[0] != want {
		t.Fatalf("forwarded %+v, want first %+v", h.sent, want)
	}
	if h.sent[1].Urgency != UrgencyNormal {
		t.Errorf("default urgency = %d", h.sent[1].Urgency)
	}
}

func TestNotifyFailureIsADBusError(t *testing.T) {
	h := start(t)
	h.fail = errors.New("the wslkit daemon is not running")
	r := h.call(t, "Notify", notifySig, notifyArgs("a", 0, "s", "b", nil, 0)...)
	if r.Type != dbus.TypeError || r.ErrorName != "org.freedesktop.Notifications.Error.Failed" {
		t.Fatalf("reply = %+v", r)
	}
	if msg, _ := r.Body[0].(string); !strings.Contains(msg, "daemon is not running") {
		t.Errorf("error text = %q", msg)
	}
}

func TestServerInformationAndCapabilities(t *testing.T) {
	h := start(t)
	r := h.call(t, "GetCapabilities", "")
	if !reflect.DeepEqual(r.Body, []any{[]any{"body"}}) {
		t.Fatalf("capabilities = %v", r.Body)
	}
	r = h.call(t, "GetServerInformation", "")
	if !reflect.DeepEqual(r.Body, []any{"wslkit", "wslkit", "test", "1.2"}) {
		t.Fatalf("server information = %v", r.Body)
	}
	r = h.call(t, "Frobnicate", "")
	if r.Type != dbus.TypeError || r.ErrorName != "org.freedesktop.DBus.Error.UnknownMethod" {
		t.Fatalf("unknown method reply = %+v", r)
	}
	r = h.call(t, "Notify", "s", "wrong")
	if r.Type != dbus.TypeError || r.ErrorName != "org.freedesktop.DBus.Error.InvalidArgs" {
		t.Fatalf("bad Notify reply = %+v", r)
	}
}

func TestCloseAndExpiryEmitNotificationClosed(t *testing.T) {
	h := start(t)
	h.call(t, "Notify", notifySig, notifyArgs("a", 0, "s", "", nil, 30)...)
	m := h.next(t)
	if m.Type != dbus.TypeSignal || m.Member != "NotificationClosed" || !reflect.DeepEqual(m.Body, []any{uint32(1), uint32(closedExpired)}) {
		t.Fatalf("expiry signal = %+v", m)
	}
	h.call(t, "Notify", notifySig, notifyArgs("a", 0, "s", "", nil, 60_000)...)
	r := h.call(t, "CloseNotification", "u", uint32(2))
	if r.Type != dbus.TypeMethodReturn {
		t.Fatalf("CloseNotification reply = %+v", r)
	}
	m = h.next(t)
	if m.Member != "NotificationClosed" || !reflect.DeepEqual(m.Body, []any{uint32(2), uint32(closedByCall)}) {
		t.Fatalf("close signal = %+v", m)
	}
}

func TestNameTaken(t *testing.T) {
	bus, c := dbustest.New()
	bus.NameReply = dbus.NameExists
	conn, err := dbus.New(c, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bus.Close() }()
	s := &Server{Conn: conn}
	if err := s.Run(context.Background()); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("Run = %v, want ErrNameTaken", err)
	}
}

func TestClean(t *testing.T) {
	n := Notification{Summary: "  Hi  ", Body: `<a href="x">link</a> &lt;3`}.Clean()
	if n.Summary != "Hi" || n.Body != "link <3" {
		t.Fatalf("Clean = %+v", n)
	}
	// Without markup, an ampersand entity is the text the client meant.
	if n := (Notification{Body: "a &lt; b"}).Clean(); n.Body != "a &lt; b" {
		t.Errorf("plain body changed: %q", n.Body)
	}
	long := strings.Repeat("é", maxBody)
	b := Notification{Body: long}.Clean().Body
	if !strings.HasSuffix(b, "…") || strings.ContainsRune(b[:len(b)-len("…")], '�') || len(b) > maxBody+len("…") {
		t.Errorf("truncated body is %d bytes, ends %q", len(b), b[len(b)-8:])
	}
}

func TestToastXML(t *testing.T) {
	got := ToastXML(Notification{App: "make", Summary: "Done <ok>", Body: "a & b\x01", Urgency: UrgencyLow}, "Ubuntu")
	want := `<toast><visual><binding template="ToastGeneric"><text hint-maxLines="2">Done &lt;ok&gt;</text><text>a &amp; b</text>` +
		`<text placement="attribution">Ubuntu · make</text></binding></visual><audio silent="true"/></toast>`
	if got != want {
		t.Fatalf("ToastXML\n got %s\nwant %s", got, want)
	}
	got = ToastXML(Notification{App: "cron", Urgency: UrgencyCritical}, "")
	if !strings.HasPrefix(got, `<toast duration="long">`) || !strings.Contains(got, `<text hint-maxLines="2">cron</text>`) || strings.Contains(got, "attribution") {
		t.Fatalf("critical toast without a summary = %s", got)
	}
}

func TestServeAndExchange(t *testing.T) {
	a, b := net.Pipe()
	var shown []Notification
	var distros []string
	go func() {
		_ = Serve(b, "Ubuntu", func(n Notification, d string) error {
			if n.Summary == "boom" {
				return errors.New("toast failed")
			}
			shown = append(shown, n)
			distros = append(distros, d)
			return nil
		})
		_ = b.Close()
	}()
	if err := Exchange(a, Notification{ID: 4, Summary: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := Exchange(a, Notification{ID: 5, Summary: "boom"}); err == nil || err.Error() != "toast failed" {
		t.Fatalf("error reply = %v", err)
	}
	_ = a.Close()
	if len(shown) != 1 || shown[0].ID != 4 || distros[0] != "Ubuntu" {
		t.Fatalf("shown %+v on %v", shown, distros)
	}
}

func TestServeRefusesAnOversizedLine(t *testing.T) {
	a, b := net.Pipe()
	errc := make(chan error, 1)
	go func() { errc <- Serve(b, "", func(Notification, string) error { return nil }) }()
	go func() { _, _ = a.Write([]byte(strings.Repeat("x", 2*maxLine))) }()
	if err := <-errc; err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("Serve = %v", err)
	}
	_ = a.Close()
}

func TestServiceFile(t *testing.T) {
	got := ServiceFileBody("/usr/local/lib/wslkit/wslkit-agent")
	if !strings.Contains(got, "\nName=org.freedesktop.Notifications\n") || !strings.HasSuffix(got, "\nExec=/usr/local/lib/wslkit/wslkit-agent notify\n") {
		t.Fatalf("service file:\n%s", got)
	}
}
