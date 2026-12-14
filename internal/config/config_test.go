package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testAPIKey = "sk-test-diana-key-12345"

// setEnv sets key to value, or leaves it unset when value is "".
// t.Setenv is always called first so the testing framework records the
// original value and restores it after the test; the subsequent
// os.Unsetenv only affects this process for the duration of the test,
// so the real user environment is never touched.
func setEnv(t *testing.T, key, value string) {
	t.Helper()
	t.Setenv(key, value)
	if value == "" {
		os.Unsetenv(key)
	}
}

// configPathFor mirrors the XDG config resolution rule under test.
func configPathFor(home, xdgConfig string) string {
	if xdgConfig != "" {
		return filepath.Join(xdgConfig, appName, "config.toml")
	}
	return filepath.Join(home, ".config", appName, "config.toml")
}

// dataDirFor mirrors the XDG data resolution rule under test.
func dataDirFor(home, xdgData string) string {
	if xdgData != "" {
		return filepath.Join(xdgData, appName)
	}
	return filepath.Join(home, ".local", "share", appName)
}

func orDefault(got, def string) string {
	if got == "" {
		return def
	}
	return got
}

// TestLoad covers defaults, XDG resolution, TOML overrides, the
// env-only API key, and validation errors.
func TestLoad(t *testing.T) {
	customWorkspace := filepath.Join(t.TempDir(), "custom-workspace")

	tests := []struct {
		name string
		// Env for the isolated run; "" leaves the var unset.
		xdgConfig string
		xdgData   string
		apiKey    string
		// configTOML is written to the resolved config path when non-empty.
		configTOML string
		// Expected resolved values; "" falls back to the package default.
		wantBaseURL   string
		wantModel     string
		wantWorkspace string
		// wantMaxIters is the expected raw MaxIters value; the zero value
		// covers "key absent or explicit 0".
		wantMaxIters int
		// wantWebPort/wantWebBind are the expected RAW web values; the
		// zero values cover "key absent" (web.Addr resolves the
		// defaults next to its consumer).
		wantWebPort int
		wantWebBind string
		// wantErr is a substring the error must contain; "" means expect success.
		wantErr string
	}{
		{
			name:        "no config file uses defaults",
			apiKey:      testAPIKey,
			wantBaseURL: defaultBaseURL,
			wantModel:   defaultModel,
		},
		{
			name:        "XDG config and data overrides honored",
			xdgConfig:   filepath.Join(t.TempDir(), "xdg-config"),
			xdgData:     filepath.Join(t.TempDir(), "xdg-data"),
			apiKey:      testAPIKey,
			configTOML:  "base_url = \"https://gateway.example.com/v1\"\n",
			wantBaseURL: "https://gateway.example.com/v1",
			wantModel:   defaultModel,
		},
		{
			name:          "toml overrides parsed",
			apiKey:        testAPIKey,
			configTOML:    "base_url = \"https://llm.internal.example.com/v1\"\nmodel = \"diana-large\"\nworkspace = \"" + customWorkspace + "\"\n",
			wantBaseURL:   "https://llm.internal.example.com/v1",
			wantModel:     "diana-large",
			wantWorkspace: customWorkspace,
		},
		{
			name:   "api key read from environment",
			apiKey: "sk-env-only-key",
		},
		{
			name:    "missing api key errors",
			wantErr: "DIANA_API_KEY",
		},
		{
			name:       "malformed toml errors",
			apiKey:     testAPIKey,
			configTOML: "base_url = \n=== not valid toml ===\n",
			wantErr:    "config.toml",
		},
		{
			name:       "base_url with non-http scheme errors",
			apiKey:     testAPIKey,
			configTOML: "base_url = \"ftp://files.example.com\"\n",
			wantErr:    "base_url",
		},
		{
			name:       "base_url without a scheme errors",
			apiKey:     testAPIKey,
			configTOML: "base_url = \"not a url\"\n",
			wantErr:    "base_url",
		},
		{
			name:         "agent max_iters parsed",
			apiKey:       testAPIKey,
			configTOML:   "[agent]\nmax_iters = 12\n",
			wantMaxIters: 12,
		},
		{
			name:       "explicit zero max_iters stays zero",
			apiKey:     testAPIKey,
			configTOML: "[agent]\nmax_iters = 0\n",
		},
		{
			name:       "negative max_iters errors",
			apiKey:     testAPIKey,
			configTOML: "[agent]\nmax_iters = -1\n",
			wantErr:    "max_iters",
		},
		{
			name:        "web port parsed",
			apiKey:      testAPIKey,
			configTOML:  "[web]\nport = 9000\n",
			wantWebPort: 9000,
		},
		{
			name:        "web bind parsed",
			apiKey:      testAPIKey,
			configTOML:  "[web]\nbind = \"0.0.0.0\"\n",
			wantWebBind: "0.0.0.0",
		},
		{
			name:       "web section absent passes zero values through",
			apiKey:     testAPIKey,
			configTOML: "model = \"diana-web\"\n",
			wantModel:  "diana-web",
		},
		{
			name:       "negative web port errors",
			apiKey:     testAPIKey,
			configTOML: "[web]\nport = -1\n",
			wantErr:    "port",
		},
		{
			name:       "web port over 65535 errors",
			apiKey:     testAPIKey,
			configTOML: "[web]\nport = 70000\n",
			wantErr:    "port",
		},
		{
			name:         "agent and web sections parse independently",
			apiKey:       testAPIKey,
			configTOML:   "[agent]\nmax_iters = 5\n[web]\nport = 9001\nbind = \"127.0.0.2\"\n",
			wantMaxIters: 5,
			wantWebPort:  9001,
			wantWebBind:  "127.0.0.2",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			setEnv(t, "XDG_CONFIG_HOME", tt.xdgConfig)
			setEnv(t, "XDG_DATA_HOME", tt.xdgData)
			setEnv(t, "DIANA_API_KEY", tt.apiKey)

			if tt.configTOML != "" {
				path := configPathFor(home, tt.xdgConfig)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatalf("MkdirAll(%s): %v", filepath.Dir(path), err)
				}
				if err := os.WriteFile(path, []byte(tt.configTOML), 0o644); err != nil {
					t.Fatalf("WriteFile(%s): %v", path, err)
				}
			}

			got, err := Load()
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Load() = %+v, want error containing %q", got, tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Load() error = %q, want it to contain %q", err.Error(), tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}

			wantDataDir := dataDirFor(home, tt.xdgData)
			want := Config{
				BaseURL:    orDefault(tt.wantBaseURL, defaultBaseURL),
				Model:      orDefault(tt.wantModel, defaultModel),
				Workspace:  orDefault(tt.wantWorkspace, filepath.Join(wantDataDir, "workspace")),
				MaxIters:   tt.wantMaxIters,
				WebPort:    tt.wantWebPort,
				WebBind:    tt.wantWebBind,
				DataDir:    wantDataDir,
				ConfigPath: configPathFor(home, tt.xdgConfig),
				APIKey:     tt.apiKey,
			}
			if got != want {
				t.Errorf("Load() = %+v,\n want %+v", got, want)
			}
			for _, dir := range []string{got.DataDir, got.Workspace} {
				fi, err := os.Stat(dir)
				if err != nil || !fi.IsDir() {
					t.Errorf("Load() did not create directory %s (err=%v)", dir, err)
				}
			}
		})
	}
}

// TestLoadAPIKeyNeverWrittenToDisk asserts that after Load, no file
// under the config or data dirs contains the API key value.
func TestLoadAPIKeyNeverWrittenToDisk(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	xdgConfig := filepath.Join(t.TempDir(), "xdg-config")
	xdgData := filepath.Join(t.TempDir(), "xdg-data")
	t.Setenv("XDG_CONFIG_HOME", xdgConfig)
	t.Setenv("XDG_DATA_HOME", xdgData)
	t.Setenv("DIANA_API_KEY", testAPIKey)

	cfgDir := filepath.Join(xdgConfig, appName)
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", cfgDir, err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("model = \"gpt-4o-mini\"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if got.APIKey != testAPIKey {
		t.Fatalf("Load() APIKey = %q, want %q", got.APIKey, testAPIKey)
	}

	for _, root := range []string{xdgConfig, xdgData} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(data), testAPIKey) {
				t.Errorf("API key value found in %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walking %s: %v", root, err)
		}
	}
}
