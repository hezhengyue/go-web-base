// Command server is the intentionally thin entry point: load and validate
// configuration, initialise logging, then hand control to app.Run.
package main

import (
	"fmt"
	"os"

	"goweb/internal/app"
	"goweb/internal/config"
	"goweb/internal/platform/logger"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		os.Exit(2)
	}
	log := logger.New(cfg.AppEnv)
	if err := app.Run(cfg, log); err != nil {
		log.Error("server stopped with error", "error", err)
		os.Exit(1)
	}
}
