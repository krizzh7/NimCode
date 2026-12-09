// Package config loads NimCode settings from defaults, YAML, environment, and flags.
package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
	"go.yaml.in/yaml/v3"
)

// Preset is a built-in provider endpoint.
type Preset struct {
	Model   string
	BaseURL string
	KeyEnv  string
}

// Presets are the initial provider adapters. All of them speak the
// OpenAI-compatible chat completions API through one client.
var Presets = map[string]Preset{
	"nvidia": {
		Model:   "nvidia/nemotron-3.5-lightning-30b-a3b",
		BaseURL: "https://integrate.api.nvidia.com/v1",
		KeyEnv:  "NVIDIA_API_KEY",
	},
	"openai": {
		Model:   "gpt-4o-mini",
		BaseURL: "https://api.openai.com/v1",
		KeyEnv:  "OPENAI_API_KEY",
	},
	"gemini": {
		// Model names change; pass --model with a current model.
		Model:   "",
		BaseURL: "https://generativelanguage.googleapis.com/v1beta",
		KeyEnv:  "GEMINI_API_KEY",
	},
	"anthropic": {
		// Model names change; pass --model with a current model.
		Model:   "",
		BaseURL: "https://api.anthropic.com/v1",
		KeyEnv:  "ANTHROPIC_API_KEY",
	},
	"openrouter": {
		Model:   "openai/gpt-4o-mini",
		BaseURL: "https://openrouter.ai/api/v1",
		KeyEnv:  "OPENROUTER_API_KEY",
	},
	"ollama": {
		Model:   "llama3.1",
		BaseURL: "http://127.0.0.1:11434/v1",
		KeyEnv:  "",
	},
	"custom": {
		Model:   "",
		BaseURL: "",
		KeyEnv:  "OPENAI_API_KEY",
	},
}

// DockerConfig controls optional container isolation for shell commands.
type DockerConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Image   string `mapstructure:"image"`
	Network bool   `mapstructure:"network"`
	Memory  string `mapstructure:"memory"`
	CPUs    string `mapstructure:"cpus"`
	Shell   string `mapstructure:"shell"`
}

// PermissionConfig is the startup permission policy.
type PermissionConfig struct {
	TrustReads       bool `mapstructure:"trust_reads"`
	AllowDestructive bool `mapstructure:"allow_destructive"`
}

// SessionConfig controls where durable state is stored.
type SessionConfig struct {
	DataDir string `mapstructure:"data_dir"`
	Encrypt bool   `mapstructure:"encrypt"`
	KeyFile string `mapstructure:"key_file"`
}

// StageConfig overrides a specialist stage.
type StageConfig struct {
	Provider       string   `mapstructure:"provider"`
	Model          string   `mapstructure:"model"`
	FallbackModels []string `mapstructure:"fallback_models"`
	MaxSteps       int      `mapstructure:"max_steps"`
	TokenBudget    int      `mapstructure:"token_budget"`
	Structured     bool     `mapstructure:"structured"`
}

// TeamConfig configures the specialist pipeline, keyed by role name
// (architect, developer, reviewer, testing, security).
type TeamConfig struct {
	Models map[string]StageConfig `mapstructure:"models"`
}

// MCPServerConfig describes one Model Context Protocol server.
type MCPServerConfig struct {
	// Command runs a stdio server. URL connects to a remote HTTP server.
	// Exactly one is required.
	Command  string            `mapstructure:"command"`
	Args     []string          `mapstructure:"args"`
	Env      map[string]string `mapstructure:"env"`
	URL      string            `mapstructure:"url"`
	TokenEnv string            `mapstructure:"token_env"`
}

// MCPConfig holds MCP servers keyed by name.
type MCPConfig struct {
	Servers map[string]MCPServerConfig `mapstructure:"servers"`
}

// PluginsConfig controls executable workspace plugins.
type PluginsConfig struct {
	Enabled bool `mapstructure:"enabled"`
}

// WorkspaceOptions tunes filesystem boundary checks.
type WorkspaceOptions struct {
	AllowCrossDevice bool `mapstructure:"allow_cross_device"`
}

// Config is the fully resolved application configuration.
type Config struct {
	Provider            string           `mapstructure:"provider"`
	Model               string           `mapstructure:"model"`
	BaseURL             string           `mapstructure:"base_url"`
	APIKeyEnv           string           `mapstructure:"api_key_env"`
	Workspace           string           `mapstructure:"workspace"`
	Theme               string           `mapstructure:"theme"`
	Sidebar             bool             `mapstructure:"sidebar"`
	AutoApprove         bool             `mapstructure:"auto_approve"`
	ShellTimeout        string           `mapstructure:"shell_timeout"`
	RequestTimeout      string           `mapstructure:"request_timeout"`
	MaxSteps            int              `mapstructure:"max_steps"`
	MaxStalledSteps     int              `mapstructure:"max_stalled_steps"`
	ContextBudget       int              `mapstructure:"context_budget"`
	ModelContextWindow  int              `mapstructure:"model_context_window"`
	ModelContextWindows map[string]int   `mapstructure:"model_context_windows"`
	HistoryBudget       int              `mapstructure:"history_budget"`
	Exclude             []string         `mapstructure:"exclude"`
	LogLevel            string           `mapstructure:"log_level"`
	Models              []string         `mapstructure:"models"`
	ReviewerModel       string           `mapstructure:"reviewer_model"`
	ReviewerProvider    string           `mapstructure:"reviewer_provider"`
	Team                TeamConfig       `mapstructure:"team"`
	MCP                 MCPConfig        `mapstructure:"mcp"`
	Plugins             PluginsConfig    `mapstructure:"plugins"`
	Docker              DockerConfig     `mapstructure:"docker"`
	Permissions         PermissionConfig `mapstructure:"permissions"`
	Session             SessionConfig    `mapstructure:"session"`
	WorkspaceOpts       WorkspaceOptions `mapstructure:"workspace_options"`
	ConfigPath          string           `mapstructure:"-"`
}

// Overrides are values set explicitly on the command line.
// Nil fields are left untouched.
type Overrides struct {
	Provider    *string
	Model       *string
	BaseURL     *string
	APIKeyEnv   *string
	Workspace   *string
	Theme       *string
	AutoApprove *bool
	Docker      *bool
	ConfigPath  *string
	LogLevel    *string
	MaxSteps    *int
}

// Load reads configuration. Precedence is defaults, then the YAML file,
// then NIMCODE_* environment variables, then explicit flag overrides.
// Secret values are never read from the file.
func Load(path string, over Overrides) (*Config, error) {
	if over.ConfigPath != nil && *over.ConfigPath != "" {
		path = *over.ConfigPath
	}
	if path == "" {
		path = DefaultConfigPath()
	}
	path = Expand(path)

	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml")
	setDefaults(v)

	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		if err := v.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
		if err := rejectSecretKeysInFile(path); err != nil {
			return nil, err
		}
	} else if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat config: %w", err)
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	cfg.ConfigPath = path
	cfg.applyPreset()
	applyEnv(&cfg)
	applyOverrides(&cfg, over)
	cfg.applyPreset()
	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func setDefaults(v *viper.Viper) {
	v.SetDefault("provider", "nvidia")
	v.SetDefault("model", "")
	v.SetDefault("base_url", "")
	v.SetDefault("api_key_env", "")
	v.SetDefault("workspace", "")
	v.SetDefault("theme", "navy")
	v.SetDefault("sidebar", true)
	v.SetDefault("auto_approve", false)
	v.SetDefault("shell_timeout", "30s")
	v.SetDefault("request_timeout", "5m")
	v.SetDefault("max_steps", 0)
	v.SetDefault("max_stalled_steps", 5)
	v.SetDefault("context_budget", 0)
	v.SetDefault("model_context_window", 0)
	v.SetDefault("model_context_windows", map[string]int{})
	v.SetDefault("history_budget", 0)
	v.SetDefault("exclude", []string{".git", "node_modules", "vendor", "dist", ".nimcode"})
	v.SetDefault("log_level", "info")
	v.SetDefault("reviewer_model", "")
	v.SetDefault("plugins.enabled", false)
	v.SetDefault("docker.enabled", false)
	v.SetDefault("docker.image", "debian:bookworm-slim")
	v.SetDefault("docker.network", false)
	v.SetDefault("docker.memory", "512m")
	v.SetDefault("docker.cpus", "1")
	v.SetDefault("docker.shell", "bash")
	v.SetDefault("permissions.trust_reads", true)
	v.SetDefault("permissions.allow_destructive", false)
	v.SetDefault("session.data_dir", "")
	v.SetDefault("session.encrypt", false)
	v.SetDefault("session.key_file", "")
	v.SetDefault("workspace_options.allow_cross_device", false)
}

// rejectSecretKeysInFile walks the raw YAML tree and rejects any key that
// would store a credential. Nested keys are checked, not just top-level ones.
// The *_env indirection (api_key_env) is allowed because it names a variable.
func rejectSecretKeysInFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	var root any
	if err := yaml.Unmarshal(data, &root); err != nil {
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	return walkSecretKeys(root, "")
}

func walkSecretKeys(v any, prefix string) error {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if isSecretKeyName(k) {
				return fmt.Errorf("config must not contain %q; set the environment variable named by api_key_env", prefix+k)
			}
			if err := walkSecretKeys(val, prefix+k+"."); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range x {
			if err := walkSecretKeys(item, prefix); err != nil {
				return err
			}
		}
	}
	return nil
}

func isSecretKeyName(k string) bool {
	n := strings.ToLower(strings.TrimSpace(k))
	n = strings.NewReplacer("_", "", "-", "", ".", "").Replace(n)
	if strings.HasSuffix(n, "env") {
		return false
	}
	switch n {
	case "apikey", "token", "accesstoken", "password", "secret", "clientsecret", "apisecret", "privatekey", "credentials":
		return true
	}
	return strings.HasSuffix(n, "password") || strings.HasSuffix(n, "secret") || strings.HasSuffix(n, "apikey")
}

func (c *Config) applyPreset() {
	p, ok := Presets[strings.ToLower(c.Provider)]
	if !ok {
		return
	}
	if c.Model == "" {
		c.Model = p.Model
	}
	if c.BaseURL == "" {
		c.BaseURL = p.BaseURL
	}
	if c.APIKeyEnv == "" {
		c.APIKeyEnv = p.KeyEnv
	}
}

func applyEnv(c *Config) {
	set := func(env string, dst *string) {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			*dst = v
		}
	}
	set("NIMCODE_PROVIDER", &c.Provider)
	set("NIMCODE_MODEL", &c.Model)
	set("NIMCODE_BASE_URL", &c.BaseURL)
	set("NIMCODE_API_KEY_ENV", &c.APIKeyEnv)
	set("NIMCODE_WORKSPACE", &c.Workspace)
	set("NIMCODE_THEME", &c.Theme)
	set("NIMCODE_SHELL_TIMEOUT", &c.ShellTimeout)
	set("NIMCODE_REQUEST_TIMEOUT", &c.RequestTimeout)
	set("NIMCODE_LOG_LEVEL", &c.LogLevel)
	set("NIMCODE_REVIEWER_MODEL", &c.ReviewerModel)
	set("NIMCODE_REVIEWER_PROVIDER", &c.ReviewerProvider)
	set("NIMCODE_DATA_DIR", &c.Session.DataDir)
	set("NIMCODE_SESSION_KEY_FILE", &c.Session.KeyFile)
	if v := os.Getenv("NIMCODE_SESSION_ENCRYPT"); v != "" {
		c.Session.Encrypt = truthy(v)
	}
	if v := os.Getenv("NIMCODE_AUTO_APPROVE"); v != "" {
		c.AutoApprove = truthy(v)
	}
	if v := os.Getenv("NIMCODE_DOCKER"); v != "" {
		c.Docker.Enabled = truthy(v)
	}
	if v := os.Getenv("NIMCODE_MAX_STEPS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.MaxSteps = n
		}
	}
	if v := os.Getenv("NIMCODE_MAX_STALLED_STEPS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.MaxStalledSteps = n
		}
	}
	if v := os.Getenv("NIMCODE_MODEL_CONTEXT_WINDOW"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.ModelContextWindow = n
		}
	}
	if v := os.Getenv("NIMCODE_CONTEXT_BUDGET"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.ContextBudget = n
		}
	}
	if v := os.Getenv("NIMCODE_HISTORY_BUDGET"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.HistoryBudget = n
		}
	}
}

func applyOverrides(c *Config, o Overrides) {
	if o.Provider != nil && *o.Provider != "" {
		c.Provider = *o.Provider
	}
	if o.Model != nil && *o.Model != "" {
		c.Model = *o.Model
	}
	if o.BaseURL != nil && *o.BaseURL != "" {
		c.BaseURL = *o.BaseURL
	}
	if o.APIKeyEnv != nil && *o.APIKeyEnv != "" {
		c.APIKeyEnv = *o.APIKeyEnv
	}
	if o.Workspace != nil && *o.Workspace != "" {
		c.Workspace = *o.Workspace
	}
	if o.Theme != nil && *o.Theme != "" {
		c.Theme = *o.Theme
	}
	if o.AutoApprove != nil {
		c.AutoApprove = *o.AutoApprove
	}
	if o.Docker != nil {
		c.Docker.Enabled = *o.Docker
	}
	if o.LogLevel != nil && *o.LogLevel != "" {
		c.LogLevel = *o.LogLevel
	}
	if o.MaxSteps != nil && *o.MaxSteps > 0 {
		c.MaxSteps = *o.MaxSteps
	}
}

func (c *Config) normalize() {
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	c.Model = strings.TrimSpace(c.Model)
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	c.APIKeyEnv = strings.TrimSpace(c.APIKeyEnv)
	c.Theme = normalizeTheme(c.Theme)
	c.LogLevel = strings.ToLower(strings.TrimSpace(c.LogLevel))
	c.ReviewerModel = strings.TrimSpace(c.ReviewerModel)
	c.ReviewerProvider = strings.ToLower(strings.TrimSpace(c.ReviewerProvider))
	for role, sc := range c.Team.Models {
		sc.Provider = strings.ToLower(strings.TrimSpace(sc.Provider))
		sc.Model = strings.TrimSpace(sc.Model)
		c.Team.Models[role] = sc
	}
	c.Workspace = Expand(strings.TrimSpace(c.Workspace))
	c.Session.DataDir = Expand(strings.TrimSpace(c.Session.DataDir))
	c.Session.KeyFile = Expand(strings.TrimSpace(c.Session.KeyFile))
	c.Docker.Image = strings.TrimSpace(c.Docker.Image)
	c.Docker.Memory = strings.TrimSpace(c.Docker.Memory)
	c.Docker.CPUs = strings.TrimSpace(c.Docker.CPUs)
	c.Docker.Shell = strings.TrimSpace(c.Docker.Shell)
	if c.Workspace == "" {
		if wd, err := os.Getwd(); err == nil {
			c.Workspace = wd
		}
	}
}

func normalizeTheme(theme string) string {
	switch strings.ToLower(strings.TrimSpace(theme)) {
	case "", "navy":
		return "navy"
	case "obsidian", "violet":
		return "obsidian"
	case "terminal", "light":
		return strings.ToLower(strings.TrimSpace(theme))
	case "mocha", "catppuccin", "catppuccin-mocha":
		return "mocha"
	case "tokyo", "tokyo-night", "tokyonight":
		return "tokyo"
	case "mono", "monochrome":
		return "mono"
	default:
		return strings.ToLower(strings.TrimSpace(theme))
	}
}

// Validate reports every invalid setting it can see.
func (c *Config) Validate() error {
	var problems []string
	if _, ok := Presets[c.Provider]; !ok {
		problems = append(problems, fmt.Sprintf("provider %q is not one of nvidia, openai, anthropic, gemini, openrouter, ollama, custom", c.Provider))
	}
	if c.Provider == "custom" && c.BaseURL == "" {
		problems = append(problems, "custom provider requires base_url")
	}
	if c.Provider == "custom" && c.Model == "" {
		problems = append(problems, "custom provider requires model")
	}
	if c.Model == "" {
		problems = append(problems, "model is empty")
	}
	if c.BaseURL == "" {
		problems = append(problems, "base_url is empty")
	} else if err := validateBaseURL(c.BaseURL); err != nil {
		problems = append(problems, err.Error())
	}
	switch c.Theme {
	case "navy", "terminal", "light", "obsidian", "mocha", "tokyo", "mono":
	default:
		problems = append(problems, fmt.Sprintf("theme %q is not obsidian, mocha, tokyo, or mono", c.Theme))
	}
	if c.MaxSteps < 0 || c.MaxSteps > 100 {
		problems = append(problems, "max_steps must be 0 (unlimited) or between 1 and 100")
	}
	if c.MaxStalledSteps < 0 || c.MaxStalledSteps > 100 {
		problems = append(problems, "max_stalled_steps must be 0 (disabled) or between 1 and 100")
	}
	if c.ModelContextWindow < 0 {
		problems = append(problems, "model_context_window must be 0 (unknown) or a positive token count")
	}
	for model, n := range c.ModelContextWindows {
		if n <= 0 {
			problems = append(problems, fmt.Sprintf("model_context_windows.%s must be a positive token count", model))
		}
	}
	if c.ContextBudget != 0 && (c.ContextBudget < 1000 || c.ContextBudget > 200000) {
		problems = append(problems, "context_budget must be 0 (unlimited) or between 1000 and 200000")
	}
	if c.HistoryBudget != 0 && (c.HistoryBudget < 2000 || c.HistoryBudget > 400000) {
		problems = append(problems, "history_budget must be 0 (disabled) or between 2000 and 400000")
	}
	if _, err := c.ShellTimeoutDuration(); err != nil {
		problems = append(problems, "shell_timeout: "+err.Error())
	} else if d, _ := c.ShellTimeoutDuration(); d < time.Second || d > 10*time.Minute {
		problems = append(problems, "shell_timeout must be between 1s and 10m")
	}
	if _, err := c.RequestTimeoutDuration(); err != nil {
		problems = append(problems, "request_timeout: "+err.Error())
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "warning", "error":
	default:
		problems = append(problems, fmt.Sprintf("log_level %q is invalid", c.LogLevel))
	}
	if c.Workspace == "" {
		problems = append(problems, "workspace is empty")
	} else if err := validateWorkspace(c.Workspace); err != nil {
		problems = append(problems, err.Error())
	}
	if c.Docker.Enabled {
		if c.Docker.Image == "" {
			problems = append(problems, "docker.image is required when docker is enabled")
		}
		if c.Docker.Shell != "bash" && c.Docker.Shell != "sh" {
			problems = append(problems, "docker.shell must be bash or sh")
		}
		if !validMemory(c.Docker.Memory) {
			problems = append(problems, "docker.memory must look like 512m or 1g")
		}
		if !validCPUs(c.Docker.CPUs) {
			problems = append(problems, "docker.cpus must be a positive number")
		}
	}
	if c.ReviewerProvider != "" {
		if _, ok := Presets[c.ReviewerProvider]; !ok {
			problems = append(problems, fmt.Sprintf("reviewer_provider %q is not a known provider preset", c.ReviewerProvider))
		}
	}
	for name, srv := range c.MCP.Servers {
		if strings.TrimSpace(srv.Command) == "" && strings.TrimSpace(srv.URL) == "" {
			problems = append(problems, fmt.Sprintf("mcp.servers.%s requires command or url", name))
		}
	}
	for role, sc := range c.Team.Models {
		if sc.Provider != "" {
			if _, ok := Presets[sc.Provider]; !ok {
				problems = append(problems, fmt.Sprintf("team.models.%s.provider %q is not a known provider preset", role, sc.Provider))
			}
		}
		if sc.MaxSteps < 0 || sc.MaxSteps > 50 {
			problems = append(problems, fmt.Sprintf("team.models.%s.max_steps must be 0-50", role))
		}
		if sc.TokenBudget < 0 || sc.TokenBudget > 2000000 {
			problems = append(problems, fmt.Sprintf("team.models.%s.token_budget must be 0-2000000", role))
		}
		for _, m := range sc.FallbackModels {
			if strings.TrimSpace(m) == "" {
				problems = append(problems, fmt.Sprintf("team.models.%s.fallback_models contains an empty name", role))
			}
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("invalid configuration:\n- %s", strings.Join(problems, "\n- "))
	}
	return nil
}

func validateBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("base_url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("base_url scheme must be http or https")
	}
	if u.Host == "" {
		return fmt.Errorf("base_url is missing a host")
	}
	if u.User != nil {
		return fmt.Errorf("base_url must not embed credentials")
	}
	return nil
}

func validateWorkspace(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("workspace: %w", err)
	}
	resolved := abs
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		resolved = real
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return fmt.Errorf("workspace %s: %w", path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace %s is not a directory", path)
	}
	clean := filepath.Clean(resolved)
	switch clean {
	case "/", "/etc", "/usr", "/bin", "/sbin", "/boot", "/proc", "/sys", "/dev", "/var", "/home":
		return fmt.Errorf("workspace %s is too broad to use safely", clean)
	}
	return nil
}

func validMemory(s string) bool {
	if s == "" {
		return false
	}
	for _, suf := range []string{"k", "m", "g", "K", "M", "G"} {
		if strings.HasSuffix(s, suf) {
			s = strings.TrimSuffix(s, suf)
			break
		}
	}
	n, err := strconv.Atoi(s)
	return err == nil && n > 0
}

func validCPUs(s string) bool {
	if s == "" {
		return false
	}
	n, err := strconv.ParseFloat(s, 64)
	return err == nil && n > 0
}

// ShellTimeoutDuration parses the configured shell timeout.
func (c *Config) ShellTimeoutDuration() (time.Duration, error) {
	return time.ParseDuration(c.ShellTimeout)
}

// RequestTimeoutDuration parses the configured provider request timeout.
func (c *Config) RequestTimeoutDuration() (time.Duration, error) {
	if strings.TrimSpace(c.RequestTimeout) == "" {
		return 5 * time.Minute, nil
	}
	return time.ParseDuration(c.RequestTimeout)
}

// APIKey returns the provider credential from the environment.
// The value is never read from the config file.
func (c *Config) APIKey() (string, error) {
	if c.APIKeyEnv == "" {
		if c.Provider == "ollama" || c.Provider == "custom" {
			return "", nil
		}
		return "", fmt.Errorf("api_key_env is empty")
	}
	v := os.Getenv(c.APIKeyEnv)
	if v == "" && c.Provider != "ollama" {
		return "", fmt.Errorf("environment variable %s is empty", c.APIKeyEnv)
	}
	return v, nil
}

// HasAPIKey reports whether a credential is present without revealing it.
func (c *Config) HasAPIKey() bool {
	if c.APIKeyEnv == "" {
		return c.Provider == "ollama"
	}
	return os.Getenv(c.APIKeyEnv) != "" || c.Provider == "ollama"
}

// DataDir is the directory used for the database, logs, and exports.
func (c *Config) DataDir() string {
	if c.Session.DataDir != "" {
		return c.Session.DataDir
	}
	return filepath.Join(HomeDir(), ".local", "share", "nimcode")
}

// DBPath is the SQLite database path.
func (c *Config) DBPath() string {
	return filepath.Join(c.DataDir(), "nimcode.db")
}

// LogPath is the structured log path.
func (c *Config) LogPath() string {
	return filepath.Join(c.DataDir(), "nimcode.log")
}

// HomeDir returns the user home directory or a temporary fallback.
func HomeDir() string {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return os.TempDir()
	}
	return h
}

// DefaultConfigPath is ~/.config/nimcode/config.yaml.
func DefaultConfigPath() string {
	return filepath.Join(HomeDir(), ".config", "nimcode", "config.yaml")
}

// Expand replaces a leading ~ with the user home directory.
func Expand(path string) string {
	if path == "" {
		return ""
	}
	if path == "~" {
		return HomeDir()
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(HomeDir(), strings.TrimPrefix(path, "~/"))
	}
	return path
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// ExampleYAML is a documented starter configuration.
func ExampleYAML() string {
	return `# NimCode configuration
# Secret values do not belong in this file.
# Set NVIDIA_API_KEY (or the variable named by api_key_env) in the environment.

provider: nvidia
model: nvidia/nemotron-3.5-lightning-30b-a3b
base_url: https://integrate.api.nvidia.com/v1
api_key_env: NVIDIA_API_KEY
workspace: ""
theme: navy
sidebar: true
auto_approve: false
shell_timeout: 30s
request_timeout: 5m
max_steps: 0            # 0 = unlimited
max_stalled_steps: 5    # 0 disables no-progress protection
context_budget: 0       # 0 = no NimCode-imposed limit
model_context_window: 0 # 0 = unknown; set to the model's real window
model_context_windows: {} # per-model overrides, e.g. {nemotron: 128000}
history_budget: 24000
log_level: info
reviewer_model: ""
reviewer_provider: ""
exclude:
  - .git
  - node_modules
  - vendor
  - dist
  - .nimcode
models:
  - nvidia/nemotron-3.5-lightning-30b-a3b
  - nvidia/nemotron-3.5-bolt-e4b
team:
  models:
    reviewer:
      model: ""
      fallback_models: []
      max_steps: 6
      token_budget: 0
      structured: false
docker:
  enabled: false
  image: debian:bookworm-slim
  network: false
  memory: 512m
  cpus: "1"
  shell: bash
permissions:
  trust_reads: true
  allow_destructive: false
session:
  data_dir: ""
  encrypt: false
  key_file: ""
workspace_options:
  allow_cross_device: false
`
}

// InitFile writes the example configuration if the destination does not exist.
func InitFile(path string) error {
	if path == "" {
		path = DefaultConfigPath()
	}
	path = Expand(path)
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("config already exists: %s", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(ExampleYAML()), 0o600)
}

// SetModel updates the model entry in an existing YAML config file without
// disturbing other settings or comments. A missing file is a no-op (the
// session database is the runtime source of truth in that case).
func SetModel(path, model string) error {
	if path == "" {
		return nil
	}
	path = Expand(path)
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	re := regexp.MustCompile(`(?m)^(\s*model:\s*).*$`)
	model = strings.TrimSpace(model)
	if re.Match(data) {
		data = re.ReplaceAll(data, []byte("${1}"+model))
	} else {
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data, '\n')
		}
		data = append(data, []byte("model: "+model+"\n")...)
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(name, path)
}
