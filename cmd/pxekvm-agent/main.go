package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/MarcelSchindel/PXE-KVM-Server/internal/agent"
)

var version = "dev"

func main() {
	cfgPath := flag.String("config", "/etc/pxekvm/agent.json", "Konfigurationsdatei")
	debug := flag.Bool("debug", false, "ausführliche Meldungen")
	ver := flag.Bool("version", false, "Version anzeigen")
	flag.Parse()
	if *ver {
		fmt.Println(version)
		return
	}
	if *debug {
		slog.SetLogLoggerLevel(slog.LevelDebug)
	}
	cfg, err := agent.LoadConfig(*cfgPath)
	if err != nil {
		slog.Error("Konfiguration", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a, err := agent.New(cfg, version)
	if err != nil {
		slog.Error("Start", "err", err)
		os.Exit(1)
	}
	a.Run(ctx)
}
