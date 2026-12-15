//go:build windows

// Package toast shows a Windows toast notification from an unpackaged
// process through WinRT, with plain syscalls into combase.dll: no cgo and no
// COM library. The sender is identified by an AppUserModelID registered under
// HKCU\Software\Classes\AppUserModelId, which is what lets an unpackaged
// process without a Start-menu shortcut post toasts (spike: spikes/toast).
package toast

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	combase                 = windows.NewLazySystemDLL("combase.dll")
	pRoInitialize           = combase.NewProc("RoInitialize")
	pRoActivateInstance     = combase.NewProc("RoActivateInstance")
	pRoGetActivationFactory = combase.NewProc("RoGetActivationFactory")
	pWindowsCreateString    = combase.NewProc("WindowsCreateString")
	pWindowsDeleteString    = combase.NewProc("WindowsDeleteString")
)

var (
	iidXmlDocumentIO      = windows.GUID{Data1: 0x6CD0E74E, Data2: 0xEE65, Data3: 0x4489, Data4: [8]byte{0x9E, 0xBF, 0xCA, 0x43, 0xE8, 0x7B, 0xA6, 0x37}}
	iidXmlDocument        = windows.GUID{Data1: 0xF7F3A506, Data2: 0x1E87, Data3: 0x42D6, Data4: [8]byte{0xBC, 0xFB, 0xB8, 0xC8, 0x09, 0xFA, 0x54, 0x94}}
	iidManagerStatics     = windows.GUID{Data1: 0x50AC103F, Data2: 0xD235, Data3: 0x4598, Data4: [8]byte{0xBB, 0xEF, 0x98, 0xFE, 0x4D, 0x1A, 0x3A, 0xD4}}
	iidToastFactory       = windows.GUID{Data1: 0x04124B20, Data2: 0x82C6, Data3: 0x4229, Data4: [8]byte{0xB1, 0x09, 0xFD, 0x9E, 0xD4, 0x66, 0x2B, 0x53}}
	iidToastNotification2 = windows.GUID{Data1: 0x9DFB9FD1, Data2: 0x143A, Data3: 0x490E, Data4: [8]byte{0x90, 0xBF, 0xB9, 0xFB, 0xA7, 0x13, 0x2D, 0xE7}}
)

// vtable slots: IUnknown (0-2) and IInspectable (3-5) come first.
const (
	slotQueryInterface = 0
	slotRelease        = 2
	slotFirst          = 6
)

type hresultError struct {
	what string
	hr   uintptr
}

func (e hresultError) Error() string { return fmt.Sprintf("%s: HRESULT %#08x", e.what, uint32(e.hr)) }

func check(what string, hr uintptr) error {
	if int32(hr) < 0 {
		return hresultError{what, hr}
	}
	return nil
}

type hstring uintptr

func newHString(s string) (hstring, error) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var h hstring
	r, _, _ := pWindowsCreateString.Call(uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&h)))
	return h, check("WindowsCreateString", r)
}

func (h hstring) free() {
	if h != 0 {
		_, _, _ = pWindowsDeleteString.Call(uintptr(h))
	}
}

// comObject is the start of every COM object: a pointer to its vtable.
type comObject struct {
	vtbl *[16]uintptr
}

type object = *comObject

func (o *comObject) call(slot int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(o.vtbl[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return r
}

func (o *comObject) release() {
	if o != nil {
		o.call(slotRelease)
	}
}

func (o *comObject) query(iid *windows.GUID, what string) (object, error) {
	var out object
	err := check(what, o.call(slotQueryInterface, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out))))
	return out, err
}

func factory(class string, iid *windows.GUID) (object, error) {
	h, err := newHString(class)
	if err != nil {
		return nil, err
	}
	defer h.free()
	var o object
	r, _, _ := pRoGetActivationFactory.Call(uintptr(h), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&o)))
	return o, check(class, r)
}

var initOnce sync.Once
var initErr error

// Toasts are posted from many goroutines;
// one lock keeps the WinRT calls of one toast together, on one OS thread
// that is joined to the multithreaded apartment first.
var mu sync.Mutex

func roInitialize() error {
	r, _, _ := pRoInitialize.Call(1) // RO_INIT_MULTITHREADED
	// S_FALSE (already initialised) and RPC_E_CHANGED_MODE are both usable.
	if uint32(r) == 0x80010106 {
		return nil
	}
	return check("RoInitialize", r)
}

// Register records the AppUserModelID toasts are posted under, with the name
// Windows shows as the sender. Idempotent.
func Register(aumid, displayName string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\AppUserModelId\`+aumid, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer func() { _ = k.Close() }()
	return k.SetStringValue("DisplayName", displayName)
}

// Show posts one toast. tag and group (at most 64 characters each) identify
// it: a later toast with the same pair replaces it.
func Show(aumid, xml, tag, group string) error {
	initOnce.Do(func() { initErr = combase.Load() })
	if initErr != nil {
		return initErr
	}
	mu.Lock()
	defer mu.Unlock()
	// Keep every call of this toast on one thread, joined to the MTA.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := roInitialize(); err != nil {
		return err
	}

	class, err := newHString("Windows.Data.Xml.Dom.XmlDocument")
	if err != nil {
		return err
	}
	defer class.free()
	var doc object
	r, _, _ := pRoActivateInstance.Call(uintptr(class), uintptr(unsafe.Pointer(&doc)))
	if err := check("XmlDocument", r); err != nil {
		return err
	}
	defer doc.release()
	io, err := doc.query(&iidXmlDocumentIO, "IXmlDocumentIO")
	if err != nil {
		return err
	}
	defer io.release()
	hx, err := newHString(xml)
	if err != nil {
		return err
	}
	defer hx.free()
	if err := check("LoadXml", io.call(slotFirst, uintptr(hx))); err != nil {
		return err
	}
	xdoc, err := doc.query(&iidXmlDocument, "IXmlDocument")
	if err != nil {
		return err
	}
	defer xdoc.release()

	tf, err := factory("Windows.UI.Notifications.ToastNotification", &iidToastFactory)
	if err != nil {
		return err
	}
	defer tf.release()
	var t object
	if err := check("CreateToastNotification", tf.call(slotFirst, uintptr(unsafe.Pointer(xdoc)), uintptr(unsafe.Pointer(&t)))); err != nil {
		return err
	}
	defer t.release()
	if tag != "" || group != "" {
		t2, err := t.query(&iidToastNotification2, "IToastNotification2")
		if err != nil {
			return err
		}
		defer t2.release()
		ht, err := newHString(tag)
		if err != nil {
			return err
		}
		defer ht.free()
		hg, err := newHString(group)
		if err != nil {
			return err
		}
		defer hg.free()
		if err := check("put_Tag", t2.call(slotFirst, uintptr(ht))); err != nil {
			return err
		}
		if err := check("put_Group", t2.call(slotFirst+2, uintptr(hg))); err != nil {
			return err
		}
	}

	ms, err := factory("Windows.UI.Notifications.ToastNotificationManager", &iidManagerStatics)
	if err != nil {
		return err
	}
	defer ms.release()
	ha, err := newHString(aumid)
	if err != nil {
		return err
	}
	defer ha.free()
	var notifier object
	if err := check("CreateToastNotifierWithId", ms.call(slotFirst+1, uintptr(ha), uintptr(unsafe.Pointer(&notifier)))); err != nil {
		return err
	}
	defer notifier.release()
	return check("Show", notifier.call(slotFirst, uintptr(unsafe.Pointer(t))))
}
