package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/0xRBell/singularity-mcp/internal/acp"
	"github.com/0xRBell/singularity-mcp/internal/bridge"
	"github.com/0xRBell/singularity-mcp/internal/config"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/httpapi"
	"github.com/0xRBell/singularity-mcp/internal/mcpserver"
	"github.com/0xRBell/singularity-mcp/internal/runner"
	"github.com/0xRBell/singularity-mcp/internal/store"
	"github.com/0xRBell/singularity-mcp/internal/webui"
)

const version = "0.1.0"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "stdio" {
		if err := runStdio(os.Args[2:]); err != nil {
			log.Fatalf("stdio bridge failed: %v", err)
		}
		return
	}

	args := os.Args[1:]
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}
	if err := runServe(args); err != nil {
		log.Fatalf("serve failed: %v", err)
	}
}

func runStdio(args []string) error {
	fs := flag.NewFlagSet("stdio", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.yaml")
	daemonURL := fs.String("url", "", "Daemon MCP URL (default http://<host>:<port>/mcp)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfgMgr, err := config.Load(*cfgPath, nil)
	if err != nil {
		return err
	}
	targetURL := *daemonURL
	if targetURL == "" {
		targetURL = cfgMgr.BaseURL() + "/mcp"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return bridge.RunStdio(ctx, targetURL, cfgMgr.Get().Server.AuthToken, os.Stdin, os.Stdout)
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.yaml")
	hostFlag := fs.String("host", "", "HTTP listen host (default 127.0.0.1)")
	portFlag := fs.Int("port", 0, "HTTP listen port (default 4737)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfgMgr, err := config.Load(*cfgPath, nil)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if *hostFlag != "" || *portFlag > 0 {
		cfgMgr.SetServerAddress(*hostFlag, *portFlag)
	}
	cfg := cfgMgr.Get()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, config.ExpandPath(cfg.Storage.DBPath))
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() { _ = st.Close() }()

	bus := events.NewBus()
	pool := acp.NewPool(nil, time.Duration(cfg.Runtime.IdleTTLSeconds)*time.Second)
	gate := acp.NewPermissionGate(time.Duration(cfg.Runtime.PermissionTimeoutSeconds) * time.Second)
	r := runner.New(cfgMgr, st, bus, pool, gate)
	defer r.Shutdown()
	r.WarmEnabledProviders(ctx)

	mcpSrv := mcpserver.New(r, version)
	defer mcpSrv.Close()

	handler := buildRootHandler(cfgMgr, r, mcpSrv)

	addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	httpSrv := &http.Server{
		Addr:    addr,
		Handler: handler,
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	log.Printf("singularity-mcp %s listening on http://%s (MCP: http://%s/mcp)", version, addr, addr)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func buildRootHandler(cfgMgr *config.Manager, r *runner.Runner, mcpSrv *mcpserver.Server) http.Handler {
	apiHandler := httpapi.New(r, version).Handler()
	mcpHandler := httpapi.AuthMiddleware(cfgMgr, mcpSrv.HTTPHandler())
	uiHandler := webui.Handler()

	mux := http.NewServeMux()
	mux.Handle("/api/", apiHandler)
	mux.Handle("/mcp", mcpHandler)
	mux.Handle("/mcp/", mcpHandler)
	mux.Handle("/", uiHandler)
	return mux
}
