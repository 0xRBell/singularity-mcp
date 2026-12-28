package acp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

type terminalInstance struct {
	id        string
	cmd       *exec.Cmd
	cancel    context.CancelFunc
	done      chan struct{}
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int64
	truncated bool
	exited    bool
	exitCode  *int64
	signal    *string
}

func (t *terminalInstance) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.limit > 0 {
		remaining := t.limit - int64(t.buf.Len())
		if remaining <= 0 {
			t.truncated = true
			return len(p), nil
		}
		if int64(len(p)) > remaining {
			_, _ = t.buf.Write(p[:remaining])
			t.truncated = true
			return len(p), nil
		}
	}
	_, _ = t.buf.Write(p)
	return len(p), nil
}

// TerminalManager manages cwd-confined child processes spawned via ACP terminal/* callbacks.
type TerminalManager struct {
	mu    sync.Mutex
	terms map[string]*terminalInstance
}

func NewTerminalManager() *TerminalManager {
	return &TerminalManager{
		terms: make(map[string]*terminalInstance),
	}
}

func (m *TerminalManager) Create(ctx context.Context, sessionCwd string, req acpsdk.CreateTerminalRequest) (acpsdk.CreateTerminalResponse, error) {
	workDir := sessionCwd
	if req.Cwd != nil && *req.Cwd != "" {
		resolved, err := ResolveInCwd(sessionCwd, *req.Cwd)
		if err != nil {
			return acpsdk.CreateTerminalResponse{}, err
		}
		workDir = resolved
	}

	termCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(termCtx, req.Command, req.Args...)
	cmd.Dir = workDir
	if len(req.Env) > 0 {
		env := cmd.Environ()
		for _, kv := range req.Env {
			env = append(env, kv.Name+"="+kv.Value)
		}
		cmd.Env = env
	}

	inst := &terminalInstance{
		id:     domain.NewID(),
		cmd:    cmd,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	if req.OutputByteLimit != nil && *req.OutputByteLimit > 0 {
		inst.limit = *req.OutputByteLimit
	}
	cmd.Stdout = inst
	cmd.Stderr = inst

	if err := cmd.Start(); err != nil {
		cancel()
		return acpsdk.CreateTerminalResponse{}, fmt.Errorf("start terminal %q: %w", req.Command, err)
	}

	go func() {
		err := cmd.Wait()
		inst.mu.Lock()
		inst.exited = true
		var code int64
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = int64(exitErr.ExitCode())
			} else {
				code = -1
			}
		}
		inst.exitCode = &code
		inst.mu.Unlock()
		close(inst.done)
	}()

	m.mu.Lock()
	m.terms[inst.id] = inst
	m.mu.Unlock()

	return acpsdk.CreateTerminalResponse{TerminalId: acpsdk.TerminalId(inst.id)}, nil
}

func (m *TerminalManager) Output(id string) (acpsdk.TerminalOutputResponse, error) {
	inst, ok := m.get(id)
	if !ok {
		return acpsdk.TerminalOutputResponse{}, domain.WrapError(domain.ErrNotFound, "terminal "+id, nil)
	}
	inst.mu.Lock()
	defer inst.mu.Unlock()
	resp := acpsdk.TerminalOutputResponse{
		Output:    inst.buf.String(),
		Truncated: inst.truncated,
	}
	if inst.exited {
		resp.ExitStatus = &acpsdk.TerminalExitStatus{
			ExitCode: inst.exitCode,
			Signal:   inst.signal,
		}
	}
	return resp, nil
}

func (m *TerminalManager) WaitForExit(ctx context.Context, id string) (acpsdk.WaitForTerminalExitResponse, error) {
	inst, ok := m.get(id)
	if !ok {
		return acpsdk.WaitForTerminalExitResponse{}, domain.WrapError(domain.ErrNotFound, "terminal "+id, nil)
	}
	select {
	case <-inst.done:
		inst.mu.Lock()
		defer inst.mu.Unlock()
		return acpsdk.WaitForTerminalExitResponse{
			ExitCode: inst.exitCode,
			Signal:   inst.signal,
		}, nil
	case <-ctx.Done():
		return acpsdk.WaitForTerminalExitResponse{}, ctx.Err()
	}
}

func (m *TerminalManager) Kill(id string) error {
	inst, ok := m.get(id)
	if !ok {
		return domain.WrapError(domain.ErrNotFound, "terminal "+id, nil)
	}
	inst.cancel()
	return nil
}

func (m *TerminalManager) Release(id string) error {
	m.mu.Lock()
	inst, ok := m.terms[id]
	if ok {
		delete(m.terms, id)
	}
	m.mu.Unlock()
	if !ok {
		return nil
	}
	inst.cancel()
	return nil
}

func (m *TerminalManager) CloseAll() {
	m.mu.Lock()
	all := make([]*terminalInstance, 0, len(m.terms))
	for _, t := range m.terms {
		all = append(all, t)
	}
	m.terms = make(map[string]*terminalInstance)
	m.mu.Unlock()
	for _, t := range all {
		t.cancel()
	}
}

func (m *TerminalManager) get(id string) (*terminalInstance, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.terms[id]
	return inst, ok
}
