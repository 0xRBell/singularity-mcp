package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/alecthomas/kong"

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

type cli struct {
	Config  string           `short:"c" env:"SINGULARITY_MCP_CONFIG" placeholder:"PATH" help:"Path to config.yaml."`
	Version kong.VersionFlag `short:"v" help:"Print version and exit."`

	Serve serveCmd `cmd:"" default:"withargs" help:"Run the HTTP daemon and dashboard (default)."`
	Stdio stdioCmd `cmd:"" help:"Bridge MCP over stdio to a running daemon."`
}

type serveCmd struct {
	Host string `help:"HTTP listen host (default 127.0.0.1, env SINGULARITY_MCP_HOST)."`
	Port int    `help:"HTTP listen port (default 4737, env SINGULARITY_MCP_PORT)."`
}

type stdioCmd struct {
	URL string `help:"Daemon MCP URL (default http://<host>:<port>/mcp)."`
}

func newParser(app *cli, opts ...kong.Option) (*kong.Kong, error) {
	baseOpts := []kong.Option{
		kong.Name("singularity-mcp"),
		kong.Description("Local MCP-to-ACP orchestration daemon and stdio bridge."),
		kong.UsageOnError(),
		kong.Vars{"version": version},
	}
	return kong.New(app, append(baseOpts, opts...)...)
}

func main() {
	var app cli
	parser, err := newParser(&app)
	if err != nil {
		log.Fatalf("init cli: %v", err)
	}
	ctx, err := parser.Parse(os.Args[1:])
	parser.FatalIfErrorf(err)
	ctx.FatalIfErrorf(ctx.Run(&app))
}

func (c *stdioCmd) Run(app *cli) error {
	cfgMgr, err := config.Load(app.Config, nil)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	targetURL := c.URL
	if targetURL == "" {
		targetURL = cfgMgr.BaseURL() + "/mcp"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return bridge.RunStdio(ctx, targetURL, cfgMgr.Get().Server.AuthToken, os.Stdin, os.Stdout)
}

func (c *serveCmd) Run(app *cli) error {
	cfgMgr, err := config.Load(app.Config, nil)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if c.Host != "" || c.Port > 0 {
		cfgMgr.SetServerAddress(c.Host, c.Port)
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
