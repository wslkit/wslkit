//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/wslkit/wslkit/internal/agent/config"
	"github.com/wslkit/wslkit/internal/dbus"
	"github.com/wslkit/wslkit/internal/notify"
)

// runNotify is `wslkit-agent notify`: the session bus starts it, as the user,
// from the activation file `wslkit sock enable notify` installs. It owns
// org.freedesktop.Notifications and sends each notification through the
// preset's socket to the Windows daemon, which shows it as a toast.
func runNotify(args []string) int {
	fs := flag.NewFlagSet("notify", flag.ContinueOnError)
	cfgPath := fs.String("config", config.GuestConfig, "agent configuration file")
	address := fs.String("bus", "", "session bus address (default: $DBUS_SESSION_BUS_ADDRESS)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	logger := log.New(os.Stderr, "wslkit-agent notify: ", 0)
	socket, err := notifySocket(*cfgPath)
	if err != nil {
		logger.Print(err)
		return 1
	}
	if *address == "" {
		*address = dbus.SessionBusAddress()
	}
	conn, err := dbus.Dial(*address, os.Getuid())
	if err != nil {
		logger.Printf("session bus %s: %v", *address, err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	s := &notify.Server{Conn: conn, Version: version, Forward: notify.DialForward(socket), Logf: logger.Printf}
	if err := s.Run(ctx); err != nil {
		if errors.Is(err, notify.ErrNameTaken) {
			logger.Printf("%v; stop it (dunst, mako, a desktop's own) to use the Windows toasts", err)
		} else {
			logger.Print(err)
		}
		return 1
	}
	return 0
}

// notifySocket finds the notify listener's socket in the agent config. The
// path was expanded for the distro's default user when the preset was enabled.
func notifySocket(path string) (string, error) {
	cfg, err := config.LoadGuest(path)
	if err != nil {
		return "", err
	}
	for _, l := range cfg.Listeners {
		if strings.EqualFold(l.Name, "notify") {
			return l.Unix, nil
		}
	}
	return "", fmt.Errorf("the notify preset is not enabled in %s: wslkit sock enable notify -d <distro>", path)
}
