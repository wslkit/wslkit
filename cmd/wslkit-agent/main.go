//go:build linux

// wslkit-agent runs inside a WSL 2 distribution. It connects to the wslkit
// daemon on the Windows host over AF_VSOCK and serves the sockets listed in
// /etc/wslkit/agent.json. Installed and started by `wslkit agent install`.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/wslkit/wslkit/internal/agent/config"
	"github.com/wslkit/wslkit/internal/agent/guest"
)

var version = "dev"

// caps lists what this agent can do, for `wslkit sock enable` to check before
// it wires a preset that needs more than relaying. An agent older than the
// flag exits with a usage error instead.
const caps = "sock notify"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "notify" {
		os.Exit(runNotify(os.Args[2:]))
	}
	cfgPath := flag.String("config", config.GuestConfig, "agent configuration file")
	showCaps := flag.Bool("caps", false, "print capabilities and exit")
	name := flag.String("name", "", "distribution name to announce (default: $WSL_DISTRO_NAME, then hostname)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("wslkit-agent", version)
		return
	}
	if *showCaps {
		fmt.Println(caps)
		return
	}
	cfg, err := config.LoadGuest(*cfgPath)
	if err != nil {
		log.Fatalf("wslkit-agent: %v", err)
	}
	if *name == "" {
		*name = os.Getenv("WSL_DISTRO_NAME")
	}
	if *name == "" {
		if h, err := os.Hostname(); err == nil {
			*name = h
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a := &guest.Agent{
		Config:  cfg,
		Name:    strings.TrimSpace(*name),
		Version: version,
		Connect: guest.VsockTransport(cfg.Port),
		Logger:  log.New(os.Stderr, "wslkit-agent: ", log.LstdFlags),
	}
	if err := a.Run(ctx); err != nil && ctx.Err() == nil {
		log.Fatalf("wslkit-agent: %v", err)
	}
}
