// Package dbus is the small part of the D-Bus wire protocol that wslkit needs
// to serve one well-known name on a session bus: SASL EXTERNAL, Hello,
// RequestName, method calls, replies, errors and signals. No reflection: a
// value is marshalled against the signature it is sent with, and unmarshalled
// into the plain Go values listed on Decode.
//
// Specification: https://dbus.freedesktop.org/doc/dbus-specification.html
package dbus

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// ObjectPath is a D-Bus object path ('o').
type ObjectPath string

// Signature is a D-Bus type signature ('g').
type Signature string

// Variant is a value with its own signature ('v').
type Variant struct {
	Sig   Signature
	Value any
}

// maxArray caps one array's length in bytes, as the specification does.
const maxArray = 64 << 20

// alignOf is the alignment of the first type code in a signature.
func alignOf(c byte) int {
	switch c {
	case 'n', 'q':
		return 2
	case 'b', 'i', 'u', 's', 'o', 'a', 'h':
		return 4
	case 'x', 't', 'd', '(', '{':
		return 8
	}
	return 1
}

// nextType splits the first complete type off a signature.
func nextType(sig string) (string, string, error) { return splitType(sig, false) }

// splitType does the work; a dictionary entry is only a type as an array's
// element.
func splitType(sig string, inArray bool) (string, string, error) {
	if sig == "" {
		return "", "", errors.New("empty signature")
	}
	if sig[0] == '{' && !inArray {
		return "", "", fmt.Errorf("dictionary entry outside an array in %q", sig)
	}
	switch sig[0] {
	case 'a':
		elem, rest, err := splitType(sig[1:], true)
		if err != nil {
			return "", "", err
		}
		return "a" + elem, rest, nil
	case '(', '{':
		closer := byte(')')
		if sig[0] == '{' {
			closer = '}'
		}
		depth := 0
		for i := 0; i < len(sig); i++ {
			switch sig[i] {
			case '(', '{':
				depth++
			case ')', '}':
				depth--
				if depth == 0 {
					if sig[i] != closer || i == 1 {
						return "", "", fmt.Errorf("malformed signature %q", sig)
					}
					if closer == '}' {
						if err := checkDict(sig[1:i]); err != nil {
							return "", "", err
						}
					}
					return sig[:i+1], sig[i+1:], nil
				}
			}
		}
		return "", "", fmt.Errorf("unterminated signature %q", sig)
	case 'y', 'b', 'n', 'q', 'i', 'u', 'x', 't', 'd', 's', 'o', 'g', 'v', 'h':
		return sig[:1], sig[1:], nil
	}
	return "", "", fmt.Errorf("unknown type code %q in signature", sig[0])
}

// Types splits a signature into its complete types.
func Types(sig string) ([]string, error) {
	var out []string
	for sig != "" {
		t, rest, err := nextType(sig)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
		sig = rest
	}
	return out, nil
}

// byteOrder is what the encoder needs from encoding/binary's orders.
type byteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

type encoder struct {
	buf   []byte
	order byteOrder
}

func (e *encoder) align(n int) {
	for len(e.buf)%n != 0 {
		e.buf = append(e.buf, 0)
	}
}

func (e *encoder) u16(v uint16) { e.align(2); e.buf = e.order.AppendUint16(e.buf, v) }
func (e *encoder) u32(v uint32) { e.align(4); e.buf = e.order.AppendUint32(e.buf, v) }
func (e *encoder) u64(v uint64) { e.align(8); e.buf = e.order.AppendUint64(e.buf, v) }

func (e *encoder) str(s string) {
	e.u32(uint32(len(s)))
	e.buf = append(e.buf, s...)
	e.buf = append(e.buf, 0)
}

func (e *encoder) sig(s string) {
	e.buf = append(e.buf, byte(len(s)))
	e.buf = append(e.buf, s...)
	e.buf = append(e.buf, 0)
}

func wrong(sig string, v any) error {
	return fmt.Errorf("cannot marshal %T as %q", v, sig)
}

// encode marshals one value against one complete type.
func (e *encoder) encode(sig string, v any) error {
	switch sig[0] {
	case 'y':
		b, ok := v.(byte)
		if !ok {
			return wrong(sig, v)
		}
		e.buf = append(e.buf, b)
	case 'b':
		b, ok := v.(bool)
		if !ok {
			return wrong(sig, v)
		}
		var u uint32
		if b {
			u = 1
		}
		e.u32(u)
	case 'n':
		x, ok := v.(int16)
		if !ok {
			return wrong(sig, v)
		}
		e.u16(uint16(x))
	case 'q':
		x, ok := v.(uint16)
		if !ok {
			return wrong(sig, v)
		}
		e.u16(x)
	case 'i':
		x, ok := v.(int32)
		if !ok {
			return wrong(sig, v)
		}
		e.u32(uint32(x))
	case 'u', 'h':
		x, ok := v.(uint32)
		if !ok {
			return wrong(sig, v)
		}
		e.u32(x)
	case 'x':
		x, ok := v.(int64)
		if !ok {
			return wrong(sig, v)
		}
		e.u64(uint64(x))
	case 't':
		x, ok := v.(uint64)
		if !ok {
			return wrong(sig, v)
		}
		e.u64(x)
	case 'd':
		x, ok := v.(float64)
		if !ok {
			return wrong(sig, v)
		}
		e.u64(math.Float64bits(x))
	case 's':
		s, ok := v.(string)
		if !ok {
			return wrong(sig, v)
		}
		e.str(s)
	case 'o':
		s, ok := v.(ObjectPath)
		if !ok {
			return wrong(sig, v)
		}
		e.str(string(s))
	case 'g':
		s, ok := v.(Signature)
		if !ok {
			return wrong(sig, v)
		}
		e.sig(string(s))
	case 'v':
		vv, ok := v.(Variant)
		if !ok {
			return wrong(sig, v)
		}
		if ts, err := Types(string(vv.Sig)); err != nil || len(ts) != 1 {
			return fmt.Errorf("variant signature %q is not one complete type", vv.Sig)
		}
		e.sig(string(vv.Sig))
		return e.encode(string(vv.Sig), vv.Value)
	case 'a':
		return e.array(sig, v)
	case '(':
		fields, ok := v.([]any)
		if !ok {
			return wrong(sig, v)
		}
		ts, err := Types(sig[1 : len(sig)-1])
		if err != nil {
			return err
		}
		if len(ts) != len(fields) {
			return fmt.Errorf("struct %q needs %d fields, got %d", sig, len(ts), len(fields))
		}
		e.align(8)
		for i, t := range ts {
			if err := e.encode(t, fields[i]); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("cannot marshal type %q", sig)
	}
	return nil
}

func (e *encoder) array(sig string, v any) error {
	elem := sig[1:]
	e.u32(0)
	lenAt := len(e.buf) - 4
	e.align(alignOf(elem[0]))
	start := len(e.buf)
	switch x := v.(type) {
	case []string:
		if elem != "s" {
			return wrong(sig, v)
		}
		for _, s := range x {
			e.str(s)
		}
	case []any:
		for _, item := range x {
			if err := e.encode(elem, item); err != nil {
				return err
			}
		}
	case map[string]Variant:
		if elem != "{sv}" {
			return wrong(sig, v)
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			e.align(8)
			e.str(k)
			if err := e.encode("v", x[k]); err != nil {
				return err
			}
		}
	default:
		return wrong(sig, v)
	}
	n := len(e.buf) - start
	if n > maxArray {
		return errors.New("array too long")
	}
	e.order.PutUint32(e.buf[lenAt:], uint32(n))
	return nil
}

// Encode marshals values against a signature with the given byte order,
// starting at an 8-aligned offset (as a message body does).
func Encode(order byteOrder, sig string, values ...any) ([]byte, error) {
	ts, err := Types(sig)
	if err != nil {
		return nil, err
	}
	if len(ts) != len(values) {
		return nil, fmt.Errorf("signature %q needs %d values, got %d", sig, len(ts), len(values))
	}
	e := &encoder{order: order}
	for i, t := range ts {
		if err := e.encode(t, values[i]); err != nil {
			return nil, err
		}
	}
	return e.buf, nil
}

type decoder struct {
	b     []byte
	off   int
	order binary.ByteOrder
	depth int
}

var errShort = errors.New("message truncated")

func (d *decoder) align(n int) error {
	for d.off%n != 0 {
		if d.off >= len(d.b) {
			return errShort
		}
		d.off++
	}
	return nil
}

func (d *decoder) take(n int) ([]byte, error) {
	if n < 0 || d.off+n > len(d.b) {
		return nil, errShort
	}
	p := d.b[d.off : d.off+n]
	d.off += n
	return p, nil
}

func (d *decoder) u32() (uint32, error) {
	if err := d.align(4); err != nil {
		return 0, err
	}
	p, err := d.take(4)
	if err != nil {
		return 0, err
	}
	return d.order.Uint32(p), nil
}

func (d *decoder) str() (string, error) {
	n, err := d.u32()
	if err != nil {
		return "", err
	}
	p, err := d.take(int(n) + 1)
	if err != nil {
		return "", err
	}
	if p[n] != 0 {
		return "", errors.New("string not NUL-terminated")
	}
	return string(p[:n]), nil
}

func (d *decoder) sig() (string, error) {
	p, err := d.take(1)
	if err != nil {
		return "", err
	}
	q, err := d.take(int(p[0]) + 1)
	if err != nil {
		return "", err
	}
	return string(q[:p[0]]), nil
}

// decode unmarshals one complete type into: byte, bool, int16, uint16, int32,
// uint32, int64, uint64, float64, string, ObjectPath, Signature, Variant,
// []any (arrays and structs) or map[string]any (dictionaries with string or
// object-path keys).
func (d *decoder) decode(sig string) (any, error) {
	d.depth++
	defer func() { d.depth-- }()
	if d.depth > 64 {
		return nil, errors.New("value nested too deeply")
	}
	switch sig[0] {
	case 'y':
		p, err := d.take(1)
		if err != nil {
			return nil, err
		}
		return p[0], nil
	case 'b':
		u, err := d.u32()
		return u != 0, err
	case 'n', 'q':
		if err := d.align(2); err != nil {
			return nil, err
		}
		p, err := d.take(2)
		if err != nil {
			return nil, err
		}
		if sig[0] == 'n' {
			return int16(d.order.Uint16(p)), nil
		}
		return d.order.Uint16(p), nil
	case 'i':
		u, err := d.u32()
		return int32(u), err
	case 'u', 'h':
		return d.u32()
	case 'x', 't', 'd':
		if err := d.align(8); err != nil {
			return nil, err
		}
		p, err := d.take(8)
		if err != nil {
			return nil, err
		}
		u := d.order.Uint64(p)
		switch sig[0] {
		case 'x':
			return int64(u), nil
		case 'd':
			return math.Float64frombits(u), nil
		}
		return u, nil
	case 's':
		return d.str()
	case 'o':
		s, err := d.str()
		return ObjectPath(s), err
	case 'g':
		s, err := d.sig()
		return Signature(s), err
	case 'v':
		s, err := d.sig()
		if err != nil {
			return nil, err
		}
		ts, err := Types(s)
		if err != nil || len(ts) != 1 {
			return nil, fmt.Errorf("variant signature %q is not one complete type", s)
		}
		v, err := d.decode(s)
		return Variant{Sig: Signature(s), Value: v}, err
	case '(':
		ts, err := Types(sig[1 : len(sig)-1])
		if err != nil {
			return nil, err
		}
		if err := d.align(8); err != nil {
			return nil, err
		}
		out := make([]any, 0, len(ts))
		for _, t := range ts {
			v, err := d.decode(t)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case 'a':
		return d.array(sig[1:])
	}
	return nil, fmt.Errorf("cannot unmarshal type %q", sig)
}

func (d *decoder) array(elem string) (any, error) {
	n, err := d.u32()
	if err != nil {
		return nil, err
	}
	if n > maxArray {
		return nil, errors.New("array too long")
	}
	if err := d.align(alignOf(elem[0])); err != nil {
		return nil, err
	}
	end := d.off + int(n)
	if end > len(d.b) {
		return nil, errShort
	}
	if elem[0] == '{' {
		kt, rest, err := nextType(elem[1 : len(elem)-1])
		if err != nil {
			return nil, err
		}
		vt, rest, err := nextType(rest)
		if err != nil || rest != "" {
			return nil, fmt.Errorf("malformed dictionary signature %q", elem)
		}
		out := map[string]any{}
		for d.off < end {
			if err := d.align(8); err != nil {
				return nil, err
			}
			k, err := d.decode(kt)
			if err != nil {
				return nil, err
			}
			v, err := d.decode(vt)
			if err != nil {
				return nil, err
			}
			out[fmt.Sprint(k)] = v
		}
		if d.off != end {
			return nil, errors.New("array length does not match its elements")
		}
		return out, nil
	}
	out := []any{}
	for d.off < end {
		v, err := d.decode(elem)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if d.off != end {
		return nil, errors.New("array length does not match its elements")
	}
	return out, nil
}

// Decode unmarshals a body against its signature.
func Decode(order binary.ByteOrder, sig string, b []byte) ([]any, error) {
	ts, err := Types(sig)
	if err != nil {
		return nil, err
	}
	d := &decoder{b: b, order: order}
	out := make([]any, 0, len(ts))
	for _, t := range ts {
		v, err := d.decode(t)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if d.off != len(b) {
		return nil, errors.New("trailing bytes after body")
	}
	return out, nil
}

// checkDict validates a dictionary entry's contents: a basic key and one
// complete value type.
func checkDict(inner string) error {
	if inner == "" || !strings.ContainsRune("ybnqiuxtdsogh", rune(inner[0])) {
		return fmt.Errorf("dictionary key must be a basic type in {%s}", inner)
	}
	ts, err := Types(inner[1:])
	if err != nil || len(ts) != 1 {
		return fmt.Errorf("dictionary entry {%s} needs exactly one value type", inner)
	}
	return nil
}
