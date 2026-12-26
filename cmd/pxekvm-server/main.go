package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/MarcelSchindel/PXE-KVM-Server/internal/server"
	"github.com/MarcelSchindel/PXE-KVM-Server/web"
)

var version = "dev"

func main() {
	cfgPath := flag.String("config", "/etc/pxekvm/server.json", "Konfigurationsdatei")
	ver := flag.Bool("version", false, "Version anzeigen")
	prov := flag.Bool("provision", false, "Ersteinrichtung mit Angaben von der Standardeingabe")
	flag.Parse()
	if *ver {
		fmt.Println(version)
		return
	}
	cfg, err := server.LoadConfig(*cfgPath)
	if err != nil {
		slog.Error("Konfiguration", "err", err)
		os.Exit(1)
	}
	cfg.Version, cfg.WebFiles = version, web.Files()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := server.New(cfg)
	if err == nil && *prov {
		if err := s.Provision(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err == nil {
		err = s.Run(ctx)
	}
	if err != nil {
		slog.Error("Server beendet", "err", err)
		os.Exit(1)
	}
}
