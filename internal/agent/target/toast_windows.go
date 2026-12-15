//go:build windows

package target

import (
	"net"
	"strconv"
	"sync"

	"github.com/wslkit/wslkit/internal/agent/config"
	"github.com/wslkit/wslkit/internal/agent/relay"
	"github.com/wslkit/wslkit/internal/notify"
	"github.com/wslkit/wslkit/internal/winapi/toast"
)

// AUMID is the sender toasts are posted under; Windows lists it by its
// display name in Settings > System > Notifications.
const AUMID = "wslkit." + config.ToastSender + ".notify"

var registerOnce sync.Once
var registerErr error

// dialToast serves one relayed stream in-process: each line is a
// notification from distro, shown as a toast.
func dialToast(distro string) relay.Duplex {
	ours, theirs := net.Pipe()
	go func() {
		defer func() { _ = ours.Close() }()
		_ = notify.Serve(ours, distro, show)
	}()
	return Wrap(theirs)
}

func show(n notify.Notification, distro string) error {
	registerOnce.Do(func() { registerErr = toast.Register(AUMID, "WSL (wslkit)") })
	if registerErr != nil {
		return registerErr
	}
	// The id is the tag and the distribution the group, so a replacing
	// notification (replaces_id) replaces the toast instead of stacking.
	return toast.Show(AUMID, notify.ToastXML(n, distro), strconv.FormatUint(uint64(n.ID), 10), truncate64(distro))
}

func truncate64(s string) string {
	r := []rune(s)
	if len(r) > 64 {
		return string(r[:64])
	}
	return s
}
