package acp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

type ProcessHandle struct {
	SessionID    string
	ProviderID   string
	Conn         *acpsdk.ClientSideConnection
	Client       *Client
	AgentCaps    acpsdk.AgentCapabilities
	InitResponse acpsdk.InitializeResponse
	ConfigOpts   []acpsdk.SessionConfigOption

	closeFn   func()
	closeOnce sync.Once
	stderr    *syncBuffer
	mu       sync.Mutex
	inUse    bool
	lastUsed time.Time
}

func (h *ProcessHandle) MarkInUse(inUse bool) {
	h.mu.Lock()
	h.inUse = inUse
	h.lastUsed = time.Now()
	h.mu.Unlock()
}

func (h *ProcessHandle) IsDead() bool {
	select {
	case <-h.Conn.Done():
		return true
	default:
		return false
	}
}

func (h *ProcessHandle) StderrTail() string {
	if h.stderr == nil {
		return ""
	}
	return h.stderr.Tail(2048)
}

func (h *ProcessHandle) Close() {
	h.closeOnce.Do(func() {
		if h.Client != nil {
			h.Client.Close()
		}
		if h.closeFn != nil {
			h.closeFn()
		}
	})
}

// Spawner launches an ACP subprocess (or in-process test transport) and runs Initialize.
type Spawner interface {
	Spawn(ctx context.Context, provider domain.ProviderConfig, cwd string, client *Client) (*ProcessHandle, error)
}

// ExecSpawner spawns real local ACP binaries over stdio.
type ExecSpawner struct{}

func (ExecSpawner) Spawn(ctx context.Context, provider domain.ProviderConfig, cwd string, client *Client) (*ProcessHandle, error) {
	cmd := exec.Command(provider.Command, provider.Args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	if len(provider.Env) > 0 {
		env := cmd.Environ()
		for k, v := range provider.Env {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderrBuf := &syncBuffer{}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start provider %q (%s): %w", provider.ID, provider.Command, err)
	}

	conn := acpsdk.NewClientSideConnection(client, stdin, stdout)
	closeFn := func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}

	initResp, err := InitializeConnection(ctx, conn)
	if err != nil {
		closeFn()
		tail := stderrBuf.Tail(1024)
		if tail != "" {
			return nil, fmt.Errorf("acp initialize %q: %w (stderr: %s)", provider.ID, err, tail)
		}
		return nil, fmt.Errorf("acp initialize %q: %w", provider.ID, err)
	}

	return &ProcessHandle{
		ProviderID:   provider.ID,
		Conn:         conn,
		Client:       client,
		AgentCaps:    initResp.AgentCapabilities,
		InitResponse: initResp,
		closeFn:      closeFn,
		stderr:       stderrBuf,
		lastUsed:     time.Now(),
	}, nil
}

func InitializeConnection(ctx context.Context, conn *acpsdk.ClientSideConnection) (acpsdk.InitializeResponse, error) {
	return conn.Initialize(ctx, acpsdk.InitializeRequest{
		ProtocolVersion: acpsdk.ProtocolVersionNumber,
		ClientCapabilities: acpsdk.ClientCapabilities{
			Fs: acpsdk.FileSystemCapabilities{
				ReadTextFile:  true,
				WriteTextFile: true,
			},
			Terminal: true,
		},
		ClientInfo: &acpsdk.Implementation{
			Name:    "singularity-mcp",
			Version: "0.1.0",
		},
	})
}

// NewHandleFromPipes constructs a ProcessHandle from custom streams (useful for in-process fake agents in tests).
func NewHandleFromPipes(ctx context.Context, providerID string, client *Client, peerInput io.Writer, peerOutput io.Reader, closeFn func()) (*ProcessHandle, error) {
	conn := acpsdk.NewClientSideConnection(client, peerInput, peerOutput)
	initResp, err := InitializeConnection(ctx, conn)
	if err != nil {
		if closeFn != nil {
			closeFn()
		}
		return nil, err
	}
	return &ProcessHandle{
		ProviderID:   providerID,
		Conn:         conn,
		Client:       client,
		AgentCaps:    initResp.AgentCapabilities,
		InitResponse: initResp,
		closeFn:      closeFn,
		stderr:       &syncBuffer{},
		lastUsed:     time.Now(),
	}, nil
}

// Pool caches warm ACP subprocesses keyed by Session ID and evicts them after idleTTL.
type Pool struct {
	spawner Spawner
	idleTTL time.Duration

	mu      sync.Mutex
	handles map[string]*ProcessHandle
	stopCh  chan struct{}
	wg      sync.WaitGroup
}

func NewPool(spawner Spawner, idleTTL time.Duration) *Pool {
	if spawner == nil {
		spawner = ExecSpawner{}
	}
	if idleTTL <= 0 {
		idleTTL = 900 * time.Second
	}
	p := &Pool{
		spawner: spawner,
		idleTTL: idleTTL,
		handles: make(map[string]*ProcessHandle),
		stopCh:  make(chan struct{}),
	}
	p.wg.Add(1)
	go p.reapLoop()
	return p
}

func (p *Pool) Get(sessionID string) (*ProcessHandle, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h, ok := p.handles[sessionID]
	if !ok {
		return nil, false
	}
	if h.IsDead() {
		delete(p.handles, sessionID)
		go h.Close()
		return nil, false
	}
	return h, true
}

func (p *Pool) Put(sessionID string, h *ProcessHandle) {
	h.SessionID = sessionID
	p.mu.Lock()
	old, exists := p.handles[sessionID]
	p.handles[sessionID] = h
	p.mu.Unlock()
	if exists && old != h {
		go old.Close()
	}
}

func (p *Pool) Evict(sessionID string) {
	p.mu.Lock()
	h, ok := p.handles[sessionID]
	if ok {
		delete(p.handles, sessionID)
	}
	p.mu.Unlock()
	if ok {
		h.Close()
	}
}

func (p *Pool) Spawn(ctx context.Context, provider domain.ProviderConfig, cwd string, client *Client) (*ProcessHandle, error) {
	return p.spawner.Spawn(ctx, provider, cwd, client)
}

func (p *Pool) TestProvider(ctx context.Context, provider domain.ProviderConfig, client *Client) (acpsdk.InitializeResponse, domain.ProviderCatalog, error) {
	h, err := p.spawner.Spawn(ctx, provider, "", client)
	if err != nil {
		return acpsdk.InitializeResponse{}, domain.ProviderCatalog{}, err
	}
	defer h.Close()

	var cat domain.ProviderCatalog
	if sessResp, sErr := h.Conn.NewSession(ctx, acpsdk.NewSessionRequest{
		Cwd:        os.TempDir(),
		McpServers: []acpsdk.McpServer{},
	}); sErr == nil {
		cat = ExtractCatalog(sessResp.ConfigOptions)
		if h.AgentCaps.SessionCapabilities.Close != nil {
			_, _ = h.Conn.CloseSession(ctx, acpsdk.CloseSessionRequest{SessionId: sessResp.SessionId})
		}
	}
	return h.InitResponse, cat, nil
}

func (p *Pool) Close() {
	close(p.stopCh)
	p.wg.Wait()

	p.mu.Lock()
	all := make([]*ProcessHandle, 0, len(p.handles))
	for _, h := range p.handles {
		all = append(all, h)
	}
	p.handles = make(map[string]*ProcessHandle)
	p.mu.Unlock()

	for _, h := range all {
		h.Close()
	}
}

func (p *Pool) reapLoop() {
	defer p.wg.Done()
	interval := p.idleTTL / 4
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	if interval > 30*time.Second {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
			p.evictExpired(time.Now())
		}
	}
}

func (p *Pool) evictExpired(now time.Time) {
	var expired []*ProcessHandle
	p.mu.Lock()
	for id, h := range p.handles {
		h.mu.Lock()
		idle := !h.inUse && (h.IsDead() || now.Sub(h.lastUsed) >= p.idleTTL)
		h.mu.Unlock()
		if idle {
			delete(p.handles, id)
			expired = append(expired, h)
		}
	}
	p.mu.Unlock()
	for _, h := range expired {
		h.Close()
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) Tail(max int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	if len(s) > max {
		return s[len(s)-max:]
	}
	return s
}
