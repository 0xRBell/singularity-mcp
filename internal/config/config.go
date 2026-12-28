package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

type ServerConfig struct {
	Host      string `yaml:"host"`
	Port      int    `yaml:"port"`
	AuthToken string `yaml:"auth_token"`
}

type StorageConfig struct {
	DBPath string `yaml:"db_path"`
}

type SecurityConfig struct {
	AllowedRoots []string `yaml:"allowed_roots"`
}

type RuntimeConfig struct {
	IdleTTLSeconds            int `yaml:"idle_ttl_seconds"`
	DefaultSyncTimeoutSeconds int `yaml:"default_sync_timeout_seconds"`
	PermissionTimeoutSeconds  int `yaml:"permission_timeout_seconds"`
}

type Config struct {
	Server    ServerConfig                     `yaml:"server"`
	Storage   StorageConfig                    `yaml:"storage"`
	Security  SecurityConfig                   `yaml:"security"`
	Runtime   RuntimeConfig                    `yaml:"runtime"`
	Providers map[string]domain.ProviderConfig `yaml:"providers"`
}

// LookPathFunc resolves an executable name on PATH.
type LookPathFunc func(file string) (string, error)

func DefaultConfig() Config {
	return Config{
		Server: ServerConfig{
			Host:      "127.0.0.1",
			Port:      4737,
			AuthToken: "",
		},
		Storage: StorageConfig{
			DBPath: "~/.local/share/singularity-mcp/state.db",
		},
		Security: SecurityConfig{
			AllowedRoots: []string{},
		},
		Runtime: RuntimeConfig{
			IdleTTLSeconds:            900,
			DefaultSyncTimeoutSeconds: 120,
			PermissionTimeoutSeconds:  300,
		},
		Providers: map[string]domain.ProviderConfig{},
	}
}

func DefaultConfigPath() string {
	if envPath := os.Getenv("SINGULARITY_MCP_CONFIG"); envPath != "" {
		return ExpandPath(envPath)
	}
	return ExpandPath("~/.config/singularity-mcp/config.yaml")
}

func ExpandPath(p string) string {
	if p == "" {
		return p
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// Manager provides thread-safe access and atomic persistence for Config.
type Manager struct {
	mu       sync.RWMutex
	path     string
	cfg      Config
	lookPath LookPathFunc
}

func Load(path string, lookPath LookPathFunc) (*Manager, error) {
	if path == "" {
		path = DefaultConfigPath()
	}
	path = ExpandPath(path)
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	if len(data) > 0 {
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	}

	applyDefaults(&cfg)
	seedPresets(&cfg, lookPath)
	applyEnvOverrides(&cfg)

	return &Manager{
		path:     path,
		cfg:      cfg,
		lookPath: lookPath,
	}, nil
}

func applyDefaults(cfg *Config) {
	def := DefaultConfig()
	if cfg.Server.Host == "" {
		cfg.Server.Host = def.Server.Host
	}
	if cfg.Server.Port == 0 {
		cfg.Server.Port = def.Server.Port
	}
	if cfg.Storage.DBPath == "" {
		cfg.Storage.DBPath = def.Storage.DBPath
	}
	if cfg.Runtime.IdleTTLSeconds <= 0 {
		cfg.Runtime.IdleTTLSeconds = def.Runtime.IdleTTLSeconds
	}
	if cfg.Runtime.DefaultSyncTimeoutSeconds <= 0 {
		cfg.Runtime.DefaultSyncTimeoutSeconds = def.Runtime.DefaultSyncTimeoutSeconds
	}
	if cfg.Runtime.PermissionTimeoutSeconds <= 0 {
		cfg.Runtime.PermissionTimeoutSeconds = def.Runtime.PermissionTimeoutSeconds
	}
	if cfg.Providers == nil {
		cfg.Providers = map[string]domain.ProviderConfig{}
	}
	for id, p := range cfg.Providers {
		p.ID = id
		if p.Name == "" {
			p.Name = id
		}
		if !p.DefaultPermissionPolicy.IsValid() {
			p.DefaultPermissionPolicy = domain.PolicyReadOnly
		}
		if p.Args == nil {
			p.Args = []string{}
		}
		if p.Env == nil {
			p.Env = map[string]string{}
		}
		cfg.Providers[id] = p
	}
}

func seedPresets(cfg *Config, lookPath LookPathFunc) {
	for id, preset := range BuiltinPresets() {
		if _, exists := cfg.Providers[id]; exists {
			continue
		}
		_, err := lookPath(preset.Command)
		preset.Enabled = err == nil
		cfg.Providers[id] = preset
	}
}

func applyEnvOverrides(cfg *Config) {
	if v := os.Getenv("SINGULARITY_MCP_HOST"); v != "" {
		cfg.Server.Host = v
	}
	if v := os.Getenv("SINGULARITY_MCP_PORT"); v != "" {
		if port, err := strconv.Atoi(v); err == nil && port > 0 {
			cfg.Server.Port = port
		}
	}
	if v := os.Getenv("SINGULARITY_MCP_AUTH_TOKEN"); v != "" {
		cfg.Server.AuthToken = v
	}
	if v := os.Getenv("SINGULARITY_MCP_DB_PATH"); v != "" {
		cfg.Storage.DBPath = v
	}
}

func (m *Manager) Get() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneConfig(m.cfg)
}

func (m *Manager) Path() string {
	return m.path
}

func (m *Manager) BaseURL() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return fmt.Sprintf("http://%s:%d", m.cfg.Server.Host, m.cfg.Server.Port)
}

func (m *Manager) Provider(id string) (domain.ProviderConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.cfg.Providers[id]
	if !ok {
		return domain.ProviderConfig{}, false
	}
	return cloneProvider(p), true
}

func (m *Manager) IsAvailable(command string) bool {
	if strings.TrimSpace(command) == "" {
		return false
	}
	_, err := m.lookPath(command)
	return err == nil
}

func (m *Manager) ListProviderSummaries(includeCommand bool) []domain.ProviderSummary {
	m.mu.RLock()
	providers := make([]domain.ProviderConfig, 0, len(m.cfg.Providers))
	for _, p := range m.cfg.Providers {
		providers = append(providers, cloneProvider(p))
	}
	m.mu.RUnlock()

	sort.Slice(providers, func(i, j int) bool {
		return providers[i].ID < providers[j].ID
	})

	out := make([]domain.ProviderSummary, 0, len(providers))
	for _, p := range providers {
		s := domain.ProviderSummary{
			ID:                      p.ID,
			Name:                    p.Name,
			Enabled:                 p.Enabled,
			Available:               m.IsAvailable(p.Command),
			DefaultPermissionPolicy: p.DefaultPermissionPolicy,
			DefaultModel:            p.DefaultModel,
			DefaultEffort:           p.DefaultEffort,
		}
		if includeCommand {
			s.Command = p.Command
			s.Args = append([]string(nil), p.Args...)
			if len(p.Env) > 0 {
				keys := make([]string, 0, len(p.Env))
				for k := range p.Env {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				s.EnvKeys = keys
			}
		}
		out = append(out, s)
	}
	return out
}

func (m *Manager) UpsertProvider(id string, p domain.ProviderConfig) (domain.ProviderSummary, error) {
	if strings.TrimSpace(id) == "" {
		return domain.ProviderSummary{}, domain.WrapError(domain.ErrInvalidInput, "provider id is required", nil)
	}
	if strings.TrimSpace(p.Command) == "" {
		return domain.ProviderSummary{}, domain.WrapError(domain.ErrInvalidInput, "provider command is required", nil)
	}
	if !p.DefaultPermissionPolicy.IsValid() {
		return domain.ProviderSummary{}, domain.WrapError(domain.ErrInvalidPolicy, fmt.Sprintf("unsupported policy %q", p.DefaultPermissionPolicy), nil)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.cfg.Providers[id]
	p.ID = id
	if p.Name == "" {
		p.Name = id
	}
	if p.Args == nil {
		p.Args = []string{}
	}
	if p.Env == nil {
		if exists {
			p.Env = cloneMap(existing.Env)
		} else {
			p.Env = map[string]string{}
		}
	}

	m.cfg.Providers[id] = cloneProvider(p)
	if err := m.saveLocked(); err != nil {
		return domain.ProviderSummary{}, err
	}

	keys := make([]string, 0, len(p.Env))
	for k := range p.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	return domain.ProviderSummary{
		ID:                      p.ID,
		Name:                    p.Name,
		Command:                 p.Command,
		Args:                    append([]string(nil), p.Args...),
		EnvKeys:                 keys,
		Enabled:                 p.Enabled,
		Available:               m.IsAvailable(p.Command),
		DefaultPermissionPolicy: p.DefaultPermissionPolicy,
		DefaultModel:            p.DefaultModel,
		DefaultEffort:           p.DefaultEffort,
	}, nil
}

func (m *Manager) SetServerAddress(host string, port int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if host != "" {
		m.cfg.Server.Host = host
	}
	if port > 0 {
		m.cfg.Server.Port = port
	}
}

func (m *Manager) saveLocked() error {
	dir := filepath.Dir(m.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}
	data, err := yaml.Marshal(&m.cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := os.Rename(tmp, m.path); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	return nil
}

func cloneConfig(in Config) Config {
	out := in
	out.Security.AllowedRoots = append([]string(nil), in.Security.AllowedRoots...)
	out.Providers = make(map[string]domain.ProviderConfig, len(in.Providers))
	for k, v := range in.Providers {
		out.Providers[k] = cloneProvider(v)
	}
	return out
}

func cloneProvider(in domain.ProviderConfig) domain.ProviderConfig {
	out := in
	out.Args = append([]string(nil), in.Args...)
	out.Env = cloneMap(in.Env)
	return out
}

func cloneMap(in map[string]string) map[string]string {
	if in == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
