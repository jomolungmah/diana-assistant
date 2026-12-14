// Package config loads diana's runtime configuration.
//
// Settings come from a single TOML file under the XDG config dir, with
// the data dir resolved via XDG. The API key is read from the
// environment (DIANA_API_KEY) only and is never read from or written
// to any file.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// Defaults used when the config file does not specify a value.
const (
	defaultBaseURL = "https://api.openai.com/v1"
	defaultModel   = "gpt-4o-mini"
	appName        = "diana"
	dirPerm        = 0o755
)

// Config is the fully resolved runtime configuration.
//
// APIKey is populated from the DIANA_API_KEY env var only. This struct
// carries no TOML tags and is never marshalled, so the key cannot leak
// into any serialized output.
type Config struct {
	BaseURL    string
	Model      string
	Workspace  string
	MaxIters   int
	WebPort    int
	WebBind    string
	DataDir    string
	ConfigPath string
	APIKey     string
}

// fileConfig mirrors the on-disk TOML schema. It deliberately omits the
// API key: secrets come from the environment only.
type fileConfig struct {
	BaseURL   string          `toml:"base_url"`
	Model     string          `toml:"model"`
	Workspace string          `toml:"workspace"`
	Agent     fileAgentConfig `toml:"agent"`
	Web       fileWebConfig   `toml:"web"`
}

// fileAgentConfig holds the settings under the [agent] TOML section.
type fileAgentConfig struct {
	MaxIters int `toml:"max_iters"`
}

// fileWebConfig holds the settings under the [web] TOML section.
type fileWebConfig struct {
	Port int    `toml:"port"`
	Bind string `toml:"bind"`
}

// Load resolves the configuration: it reads the optional TOML file
// ($XDG_CONFIG_HOME/diana/config.toml, falling back to
// $HOME/.config/diana/config.toml), validates the result, requires
// DIANA_API_KEY to be set, and creates the data and workspace dirs.
// A missing config file is not an error: defaults are used.
func Load() (Config, error) {
	cfg := Config{
		ConfigPath: configPath(),
		DataDir:    dataDir(),
	}

	f, err := readFileConfig(cfg.ConfigPath)
	if err != nil {
		return Config{}, err
	}

	cfg.BaseURL = defaultBaseURL
	if f.BaseURL != "" {
		cfg.BaseURL = f.BaseURL
	}
	cfg.Model = defaultModel
	if f.Model != "" {
		cfg.Model = f.Model
	}
	cfg.Workspace = filepath.Join(cfg.DataDir, "workspace")
	if f.Workspace != "" {
		cfg.Workspace = f.Workspace
	}
	// MaxIters passes through raw: zero (absent or explicit) means the
	// agent-side DefaultMaxIters, which Agent.Run applies.
	cfg.MaxIters = f.Agent.MaxIters
	// WebPort/WebBind pass through raw, mirroring MaxIters: zero/""
	// (absent or explicit) means web.DefaultPort / web.DefaultBind,
	// which web.Addr resolves next to their consumer. Bind is not
	// validated here: a malformed bind fails fast at Listen.
	cfg.WebPort = f.Web.Port
	cfg.WebBind = f.Web.Bind

	if err := validate(cfg); err != nil {
		return Config{}, err
	}

	apiKey := os.Getenv("DIANA_API_KEY")
	if apiKey == "" {
		return Config{}, errors.New("DIANA_API_KEY is not set; export DIANA_API_KEY with your API key")
	}
	cfg.APIKey = apiKey

	if err := os.MkdirAll(cfg.DataDir, dirPerm); err != nil {
		return Config{}, fmt.Errorf("creating data dir %s: %w", cfg.DataDir, err)
	}
	if err := os.MkdirAll(cfg.Workspace, dirPerm); err != nil {
		return Config{}, fmt.Errorf("creating workspace dir %s: %w", cfg.Workspace, err)
	}

	return cfg, nil
}

// validate checks the resolved configuration. Error messages name the
// offending field.
func validate(cfg Config) error {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil {
		return fmt.Errorf("base_url %q is not a valid URL: %w", cfg.BaseURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("base_url %q must use the http or https scheme", cfg.BaseURL)
	}
	if u.Host == "" {
		return fmt.Errorf("base_url %q must include a host", cfg.BaseURL)
	}
	if cfg.Model == "" {
		return errors.New("model must not be empty")
	}
	if cfg.MaxIters < 0 {
		return fmt.Errorf("max_iters %d must not be negative; 0 or omitting the key uses the default", cfg.MaxIters)
	}
	if cfg.WebPort < 0 {
		return fmt.Errorf("port %d must not be negative; 0 or omitting the key uses the default", cfg.WebPort)
	}
	if cfg.WebPort > 65535 {
		return fmt.Errorf("port %d must be at most 65535", cfg.WebPort)
	}
	return nil
}

// readFileConfig parses the TOML config file. A missing file is not an
// error; the returned zero value means "use defaults".
func readFileConfig(path string) (fileConfig, error) {
	var f fileConfig
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, fmt.Errorf("reading config file %s: %w", path, err)
	}
	if err := toml.Unmarshal(data, &f); err != nil {
		return f, fmt.Errorf("parsing config file %s: %w", path, err)
	}
	return f, nil
}

// configPath returns $XDG_CONFIG_HOME/diana/config.toml, falling back
// to $HOME/.config/diana/config.toml.
func configPath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, appName, "config.toml")
	}
	return filepath.Join(os.Getenv("HOME"), ".config", appName, "config.toml")
}

// dataDir returns $XDG_DATA_HOME/diana, falling back to
// $HOME/.local/share/diana.
func dataDir() string {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Join(dir, appName)
	}
	return filepath.Join(os.Getenv("HOME"), ".local", "share", appName)
}
