package dbus

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"strings"
	"testing"
)

func TestTypes(t *testing.T) {
	got, err := Types("susssasa{sv}i")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"s", "u", "s", "s", "s", "as", "a{sv}", "i"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Types = %q, want %q", got, want)
	}
	for _, bad := range []string{"(", "a", "{s}", "()", "(s}", "z", "a{sv"} {
		if _, err := Types(bad); err == nil {
			t.Errorf("Types(%q) accepted a malformed signature", bad)
		}
	}
}

// The Notify call, the one wslkit receives most, survives a round trip with
// its alignment padding in both byte orders.
func TestNotifyBodyRoundTrip(t *testing.T) {
	const sig = "susssasa{sv}i"
	hints := map[string]Variant{
		"urgency":       {Sig: "y", Value: byte(2)},
		"desktop-entry": {Sig: "s", Value: "org.example.app"},
		"transient":     {Sig: "b", Value: true},
		"x":             {Sig: "i", Value: int32(-7)},
		"value":         {Sig: "(iu)", Value: []any{int32(1), uint32(2)}},
	}
	in := []any{"app", uint32(7), "icon", "Summary", "Body", []string{"default", "Open"}, hints, int32(-1)}
	for _, order := range []byteOrder{binary.LittleEndian, binary.BigEndian} {
		b, err := Encode(order, sig, in...)
		if err != nil {
			t.Fatal(err)
		}
		out, err := Decode(order, sig, b)
		if err != nil {
			t.Fatal(err)
		}
		if out[0] != "app" || out[1] != uint32(7) || out[3] != "Summary" || out[7] != int32(-1) {
			t.Fatalf("%v: scalars = %#v", order, out)
		}
		if !reflect.DeepEqual(out[5], []any{"default", "Open"}) {
			t.Fatalf("%v: actions = %#v", order, out[5])
		}
		h := out[6].(map[string]any)
		if h["urgency"] != (Variant{Sig: "y", Value: byte(2)}) || h["transient"] != (Variant{Sig: "b", Value: true}) {
			t.Fatalf("%v: hints = %#v", order, h)
		}
		if v := h["value"].(Variant).Value; !reflect.DeepEqual(v, []any{int32(1), uint32(2)}) {
			t.Fatalf("%v: struct hint = %#v", order, v)
		}
	}
}

// A known encoding: the specification's alignment rules put 3 bytes of
// padding after the byte, and the array length counts no padding before its
// first 8-aligned element.
func TestEncodingIsAligned(t *testing.T) {
	b, err := Encode(binary.LittleEndian, "ya{sv}", byte(1), map[string]Variant{"k": {Sig: "u", Value: uint32(5)}})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		1, 0, 0, 0, // y + padding to 4
		16, 0, 0, 0, // array length: the one dict entry, from offset 8
		1, 0, 0, 0, 'k', 0, // key "k"
		1, 'u', 0, // variant signature
		0, 0, 0, // pad to 4
		5, 0, 0, 0, // value
	}
	if !bytes.Equal(b, want) {
		t.Fatalf("encoding\n got %v\nwant %v", b, want)
	}
}

func TestMessageRoundTrip(t *testing.T) {
	m := &Message{Type: TypeMethodCall, Serial: 3, Path: "/org/freedesktop/Notifications", Interface: "org.freedesktop.Notifications",
		Member: "GetCapabilities", Destination: "org.freedesktop.Notifications"}
	b, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if len(b)%8 != 0 {
		t.Fatalf("a message without a body must end 8-aligned, got %d bytes", len(b))
	}
	got, err := ReadMessage(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if got.Member != m.Member || got.Path != m.Path || got.Serial != 3 || got.Destination != m.Destination {
		t.Fatalf("round trip = %+v", got)
	}

	r := &Message{Type: TypeMethodReturn, Serial: 9, ReplySerial: 3, Signature: "as", Body: []any{[]string{"body"}}}
	b, _ = r.Marshal()
	got, err = ReadMessage(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if got.ReplySerial != 3 || !reflect.DeepEqual(got.Body, []any{[]any{"body"}}) {
		t.Fatalf("reply = %+v", got)
	}
}

func TestReadMessageRejectsBadInput(t *testing.T) {
	m := &Message{Type: TypeSignal, Path: "/a", Interface: "a.b", Member: "C", Signature: "s", Body: []any{"x"}}
	b, _ := m.Marshal()
	if _, err := ReadMessage(bytes.NewReader(b[:len(b)-3])); err == nil {
		t.Error("a truncated message was accepted")
	}
	huge := append([]byte(nil), b...)
	binary.LittleEndian.PutUint32(huge[4:], 1<<30)
	if _, err := ReadMessage(bytes.NewReader(huge)); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("an oversized body was not refused: %v", err)
	}
	bad := append([]byte(nil), b...)
	bad[0] = 'x'
	if _, err := ReadMessage(bytes.NewReader(bad)); err == nil {
		t.Error("a bad endianness byte was accepted")
	}
	// A string whose length runs past the body.
	lie := append([]byte(nil), b...)
	binary.LittleEndian.PutUint32(lie[len(lie)-6:], 200)
	if _, err := ReadMessage(bytes.NewReader(lie)); err == nil {
		t.Error("a string longer than its body was accepted")
	}
}

func TestUnixPath(t *testing.T) {
	for in, want := range map[string]string{
		"unix:path=/run/user/1000/bus":         "/run/user/1000/bus",
		"unix:abstract=/tmp/dbus-x,guid=abc":   "@/tmp/dbus-x",
		"unix:path=/tmp/with%20space,guid=abc": "/tmp/with space",
	} {
		got, ok := unixPath(in)
		if !ok || got != want {
			t.Errorf("unixPath(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if _, ok := unixPath("tcp:host=localhost,port=1"); ok {
		t.Error("a tcp address was taken for a unix socket")
	}
}
