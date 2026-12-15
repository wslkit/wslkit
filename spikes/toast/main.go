//go:build windows

// Spike, kept as a manual check: show a Windows toast from an unpackaged Go
// process through WinRT (internal/winapi/toast), with no cgo. Run it and
// look; Windows also records the sender under
// HKCU\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings.
//
//	go run ./spikes/toast "message"
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/wslkit/wslkit/internal/notify"
	"github.com/wslkit/wslkit/internal/winapi/toast"
)

const aumid = "wslkit.spike.toast"

func main() {
	if err := toast.Register(aumid, "wslkit toast spike"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	n := notify.Notification{ID: 1, App: "spike", Summary: "wslkit toast spike", Body: strings.Join(os.Args[1:], " "), Urgency: notify.UrgencyNormal}
	if err := toast.Show(aumid, notify.ToastXML(n, "Windows"), "1", "spike"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("shown")
}
