// Command hub is the psp-deck server.
//
//	hub -config hub.toml       run the hub
//	hub genkey [-out deck.key] create a new pre-shared key
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/fabianferno/cyberdeck/hub/agents"
	"github.com/fabianferno/cyberdeck/hub/audit"
	"github.com/fabianferno/cyberdeck/hub/server"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "hub:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "genkey" {
		fs := flag.NewFlagSet("genkey", flag.ContinueOnError)
		out := fs.String("out", "deck.key", "key file to create")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := genKey(*out); err != nil {
			return err
		}
		fmt.Printf("wrote %s (32 bytes). Copy it to the PSP as ms0:/PSP/GAME/DECK/deck.key and never commit it.\n", *out)
		return nil
	}

	fs := flag.NewFlagSet("hub", flag.ContinueOnError)
	cfgPath := fs.String("config", "hub.toml", "path to hub.toml")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	cfg.Server.Logger = log
	auditLog, err := audit.Open(cfg.AuditLog)
	if err != nil {
		return fmt.Errorf("audit log: %w", err)
	}
	defer auditLog.Close()
	cfg.Server.Audit = auditLog
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.DemoAgents {
		m := agents.NewManager(&agents.Demo{})
		m.Logger = log
		go m.Run(ctx)
		cfg.Server.Agents = m
		log.Info("AGENTS tab: demo adapter (fake agents; set demo_agents = false for real use)")
	}
	srv, err := server.New(cfg.Server)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	log.Info("hub listening", "addr", ln.Addr().String(), "audit_log", cfg.AuditLog)
	return srv.Serve(ctx, ln)
}
