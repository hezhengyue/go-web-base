package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/hezhengyue/go-web-base/platform/baseapp"
	"github.com/hezhengyue/go-web-base/platform/config"
)

func main() {
	serviceMetaFlag := flag.Bool("print-service-metadata", false, "print derived OS service identity and exit")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("load config failed", "error", err)
		os.Exit(1)
	}
	opts := baseapp.Options{
		AppID:       "externalapp",
		DisplayName: "External App",
		Modules:     Modules(),
	}
	if *serviceMetaFlag {
		meta, err := baseapp.ServiceMetadata(opts)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("name=%s display=%s linux_user=%s\n", meta.Name, meta.DisplayName, meta.LinuxUser)
		return
	}

	app, err := baseapp.Open(cfg, opts)
	if err != nil {
		slog.Error("open base app failed", "error", err)
		os.Exit(1)
	}
	defer app.Close()
	if app.Bootstrapped() {
		fmt.Printf("initial administrator password: %s\n", app.InitialAdminPassword())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx); err != nil {
		slog.Error("run failed", "error", err)
		os.Exit(1)
	}
}
