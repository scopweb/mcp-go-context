package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/scopweb/mcp-go-context/internal/buildinfo"
	"github.com/scopweb/mcp-go-context/internal/config"
	"github.com/scopweb/mcp-go-context/internal/server"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "checkpoint" {
		os.Exit(runCheckpoint(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "vault" {
		os.Exit(runVault(os.Args[2:]))
	}
	var (
		configPath = flag.String("config", "", "Path to configuration file")
		transport  = flag.String("transport", "stdio", "Transport type: stdio, http, or sse")
		port       = flag.Int("port", 3000, "Port for HTTP/SSE transport")
		verbose    = flag.Bool("verbose", false, "Enable verbose logging")
		showVer    = flag.Bool("version", false, "Show version information")
	)

	flag.Parse()

	if *showVer {
		fmt.Printf("MCP Context Server v%s (commit: %s)\n", buildinfo.Version, buildinfo.Commit)
		os.Exit(0)
	}

	// stdio transport owns stdout. Logs always go to stderr, including --verbose.
	log.SetOutput(os.Stderr)
	if *verbose {
		log.SetFlags(log.LstdFlags | log.Lshortfile)
	}

	// Load configuration
	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	// Override transport settings from flags
	if *transport != "" {
		cfg.Transport.Type = *transport
	}
	if *port != 0 {
		cfg.Transport.Port = *port
	}

	// Create server
	srv, err := server.New(cfg)
	if err != nil {
		log.Fatalf("Failed to create server: %v", err)
	}

	// Setup graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-sigChan
		log.Println("Shutting down server...")
		cancel()
	}()

	// Start server
	log.Printf("Starting MCP Context Server v%s on %s...", buildinfo.Version, cfg.Transport.Type)
	if err := srv.Start(ctx); err != nil {
		log.Fatalf("Server error: %v", err)
	}
}
