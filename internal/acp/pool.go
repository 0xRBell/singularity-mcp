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

// SessionConfigState tracks the latest ACP configOptions and applied model/effort for one ACP session.
type SessionConfigState struct {
	ConfigOpts    []acpsdk.SessionConfigOption
	AppliedModel  string
	AppliedEffort string
}

type ProcessHandle struct {
	ProviderID   string
	Conn         *acpsdk.ClientSideConnection
	Client       *Client
	AgentCaps    acpsdk.AgentCapabilities
	InitResponse acpsdk.InitializeResponse

	closeFn       func()
	closeOnce     sync.Once
	stderr        *syncBuffer
	mu            sync.Mutex
	inUseCount    int
	lastUsed      time.Time
	sessionConfig map[string]*SessionConfigState
}

func (h *ProcessHandle) AcquireTurn() {
	h.mu.Lock()
	h.inUseCount++
	h.lastUsed = time.Now()
	h.mu.Unlock()
}

func (h *ProcessHandle) ReleaseTurn() {
	h.mu.Lock()
	if h.inUseCount > 0 {
		h.inUseCount--
	}
	h.lastUsed = time.Now()
	h.mu.Unlock()
}

func (h *ProcessHandle) GetSessionConfig(acpSessionID string) SessionConfigState {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessionConfig == nil {
		return SessionConfigState{}
	}
	st, ok := h.sessionConfig[acpSessionID]
	if !ok {
		return SessionConfigState{}
	}
	return *st
}

func (h *ProcessHandle) SetSessionConfig(acpSessionID string, opts []acpsdk.SessionConfigOption, appliedModel, appliedEffort string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessionConfig == nil {
		h.sessionConfig = make(map[string]*SessionConfigState)
	}
	st, ok := h.sessionConfig[acpSessionID]
	if !ok {
		st = &SessionConfigState{}
		h.sessionConfig[acpSessionID] = st
	}
	if opts != nil {
		st.ConfigOpts = opts
	}
	if appliedModel != "" {
		st.AppliedModel = appliedModel
	}
	if appliedEffort != "" {
		st.AppliedEffort = appliedEffort
	}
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

type spawnCall struct {
	done   chan struct{}
	handle *ProcessHandle
	err    error
}

// Pool caches shared warm ACP subprocesses keyed by Provider ID (multiplexing
// multiple Sessions over each process) and evicts idle processes after idleTTL.
type Pool struct {
	spawner Spawner
	idleTTL time.Duration

	mu           sync.Mutex
	byProvider   map[string]*ProcessHandle
	sessToHandle map[string]*ProcessHandle
	spawning     map[string]*spawnCall
	stopCh       chan struct{}
	wg           sync.WaitGroup
}

func NewPool(spawner Spawner, idleTTL time.Duration) *Pool {
	if spawner == nil {
		spawner = ExecSpawner{}
	}
	if idleTTL <= 0 {
		idleTTL = 900 * time.Second
	}
	p := &Pool{
		spawner:      spawner,
		idleTTL:      idleTTL,
		byProvider:   make(map[string]*ProcessHandle),
		sessToHandle: make(map[string]*ProcessHandle),
		spawning:     make(map[string]*spawnCall),
		stopCh:       make(chan struct{}),
	}
	p.wg.Add(1)
	go p.reapLoop()
	return p
}

// Get returns the warm handle for sessionID if that session is attached to a live shared process.
func (p *Pool) Get(sessionID string) (*ProcessHandle, bool) {
	p.mu.Lock()
	h, ok := p.sessToHandle[sessionID]
	if !ok {
		p.mu.Unlock()
		return nil, false
	}
	if h.IsDead() {
		p.detachHandleLocked(h)
		p.mu.Unlock()
		go h.Close()
		return nil, false
	}
	p.mu.Unlock()
	return h, true
}

// GetOrSpawnProvider returns the live shared ProcessHandle for provider.ID, spawning one if needed.
// Concurrent callers for the same provider share a single spawn.
func (p *Pool) GetOrSpawnProvider(ctx context.Context, provider domain.ProviderConfig, makeClient func() *Client) (*ProcessHandle, error) {
	for {
		p.mu.Lock()
		if h, ok := p.byProvider[provider.ID]; ok {
			if !h.IsDead() {
				h.mu.Lock()
				h.lastUsed = time.Now()
				h.mu.Unlock()
				p.mu.Unlock()
				return h, nil
			}
			p.detachHandleLocked(h)
			go h.Close()
		}

		if call, inFlight := p.spawning[provider.ID]; inFlight {
			p.mu.Unlock()
			select {
			case <-call.done:
				if call.err != nil {
					return nil, call.err
				}
				if call.handle != nil && !call.handle.IsDead() {
					return call.handle, nil
				}
				// Handle died immediately; loop and retry.
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}

		call := &spawnCall{done: make(chan struct{})}
		p.spawning[provider.ID] = call
		p.mu.Unlock()

		client := makeClient()
		spawnCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		h, err := p.spawner.Spawn(spawnCtx, provider, "", client)
		cancel()
		if err != nil {
			client.Close()
		}

		p.mu.Lock()
		delete(p.spawning, provider.ID)
		if err == nil {
			if old, exists := p.byProvider[provider.ID]; exists && old != h {
				p.detachHandleLocked(old)
				go old.Close()
			}
			p.byProvider[provider.ID] = h
		}
		call.handle = h
		call.err = err
		close(call.done)
		p.mu.Unlock()

		if err != nil {
			return nil, err
		}
		return h, nil
	}
}

// AttachSession records that sessionID is currently loaded on handle h.
func (p *Pool) AttachSession(sessionID string, h *ProcessHandle) {
	p.mu.Lock()
	p.sessToHandle[sessionID] = h
	p.mu.Unlock()
}

// Put registers handle h for its provider and attaches sessionID to it.
func (p *Pool) Put(sessionID string, h *ProcessHandle) {
	p.mu.Lock()
	if h.ProviderID != "" {
		if old, exists := p.byProvider[h.ProviderID]; exists && old != h {
			p.detachHandleLocked(old)
			go old.Close()
		}
		p.byProvider[h.ProviderID] = h
	}
	p.sessToHandle[sessionID] = h
	p.mu.Unlock()
}

// Evict evicts either a provider handle (if key is a providerID) or the handle hosting sessionID.
func (p *Pool) Evict(key string) {
	p.mu.Lock()
	h, ok := p.byProvider[key]
	if !ok {
		h, ok = p.sessToHandle[key]
	}
	if ok {
		p.detachHandleLocked(h)
	}
	p.mu.Unlock()
	if ok {
		h.Close()
	}
}

// EvictHandle evicts target only if it is still the registered handle for its provider.
func (p *Pool) EvictHandle(target *ProcessHandle) {
	if target == nil {
		return
	}
	p.mu.Lock()
	cur := p.byProvider[target.ProviderID]
	matched := cur == target
	if matched {
		p.detachHandleLocked(target)
	}
	p.mu.Unlock()
	if matched {
		target.Close()
	}
}

func (p *Pool) detachHandleLocked(target *ProcessHandle) {
	if target.ProviderID != "" && p.byProvider[target.ProviderID] == target {
		delete(p.byProvider, target.ProviderID)
	}
	for sid, h := range p.sessToHandle {
		if h == target {
			delete(p.sessToHandle, sid)
		}
	}
}

func (p *Pool) Spawn(ctx context.Context, provider domain.ProviderConfig, cwd string, client *Client) (*ProcessHandle, error) {
	return p.spawner.Spawn(ctx, provider, cwd, client)
}

// WarmProvider ensures a shared process is running for provider and optionally probes its catalog
// on that same warm process (without spawning a throwaway process).
func (p *Pool) WarmProvider(ctx context.Context, provider domain.ProviderConfig, makeClient func() *Client, probeCatalog bool) (domain.ProviderCatalog, error) {
	h, err := p.GetOrSpawnProvider(ctx, provider, makeClient)
	if err != nil {
		return domain.ProviderCatalog{}, err
	}
	if !probeCatalog {
		return domain.ProviderCatalog{}, nil
	}
	h.AcquireTurn()
	defer h.ReleaseTurn()
	sessResp, err := h.Conn.NewSession(ctx, acpsdk.NewSessionRequest{
		Cwd:        os.TempDir(),
		McpServers: []acpsdk.McpServer{},
	})
	if err != nil {
		return domain.ProviderCatalog{}, err
	}
	cat := ExtractCatalog(sessResp.ConfigOptions)
	if h.AgentCaps.SessionCapabilities.Close != nil {
		_, _ = h.Conn.CloseSession(ctx, acpsdk.CloseSessionRequest{SessionId: sessResp.SessionId})
	}
	return cat, nil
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
	all := make([]*ProcessHandle, 0, len(p.byProvider))
	for _, h := range p.byProvider {
		all = append(all, h)
	}
	p.byProvider = make(map[string]*ProcessHandle)
	p.sessToHandle = make(map[string]*ProcessHandle)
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
	for _, h := range p.byProvider {
		h.mu.Lock()
		idle := h.inUseCount == 0 && (h.IsDead() || now.Sub(h.lastUsed) >= p.idleTTL)
		h.mu.Unlock()
		if idle {
			p.detachHandleLocked(h)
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
