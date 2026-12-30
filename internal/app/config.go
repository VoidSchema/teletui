// config.go resolves teletui's on-disk paths and loads or saves first-run API credentials.
package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds the Telegram API credentials used to build the MTProto client.
type Config struct {
	AppID   int    `json:"app_id"`
	APIHash string `json:"api_hash"`
}

// Paths lists every file teletui reads or writes under the user's config and data directories.
type Paths struct {
	ConfigDir   string
	DataDir     string
	ConfigFile  string
	SessionFile string
	PeersDB     string
	LogFile     string
}

// ResolvePaths computes teletui's paths from XDG_DIRS or the user's home directory.
func ResolvePaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("resolve home directory: %w", err)
	}
	configBase := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if configBase == "" {
		configBase = filepath.Join(home, ".config")
	}
	dataBase := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	if dataBase == "" {
		dataBase = filepath.Join(home, ".local", "share")
	}
	return PathsFor(filepath.Join(configBase, "teletui"), filepath.Join(dataBase, "teletui")), nil
}

// PathsFor returns the concrete file layout for a config directory and data directory.
func PathsFor(configDir, dataDir string) Paths {
	return Paths{
		ConfigDir:   configDir,
		DataDir:     dataDir,
		ConfigFile:  filepath.Join(configDir, "config.json"),
		SessionFile: filepath.Join(dataDir, "session.json"),
		PeersDB:     filepath.Join(dataDir, "peers.db"),
		LogFile:     filepath.Join(dataDir, "teletui.log"),
	}
}

// EnsureDirs creates the private config and data directories when missing.
func (p Paths) EnsureDirs() error {
	if err := os.MkdirAll(p.ConfigDir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	if err := os.MkdirAll(p.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	return nil
}

func validateConfig(cfg Config) error {
	if cfg.AppID <= 0 {
		return errors.New("API ID must be a positive integer")
	}
	if strings.TrimSpace(cfg.APIHash) == "" {
		return errors.New("API hash is empty")
	}
	return nil
}

// LoadConfig reads credentials saved by the first-run wizard. The bool reports whether the file exists.
func LoadConfig(path string) (Config, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, false, nil
		}
		return Config{}, false, fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, false, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.APIHash = strings.TrimSpace(cfg.APIHash)
	if err := validateConfig(cfg); err != nil {
		return Config{}, false, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return cfg, true, nil
}

// SaveConfig stores credentials with owner-only permissions.
func SaveConfig(path string, cfg Config) error {
	cfg.APIHash = strings.TrimSpace(cfg.APIHash)
	if err := validateConfig(cfg); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace config: %w", err)
	}
	return nil
}

// ResolveCredentials prefers APP_ID/APP_HASH from the environment, then the saved config.
// ok is false when the TUI should run the first-run credentials wizard.
func ResolveCredentials(configPath string, getenv func(string) string) (cfg Config, ok bool, err error) {
	idRaw := strings.TrimSpace(getenv("APP_ID"))
	hashRaw := strings.TrimSpace(getenv("APP_HASH"))
	if idRaw != "" || hashRaw != "" {
		if idRaw == "" || hashRaw == "" {
			return Config{}, false, errors.New("APP_ID and APP_HASH must be set together")
		}
		id, convErr := strconv.Atoi(idRaw)
		if convErr != nil || id <= 0 {
			return Config{}, false, fmt.Errorf("APP_ID must be a positive integer, got %q", idRaw)
		}
		cfg = Config{AppID: id, APIHash: hashRaw}
		if err := validateConfig(cfg); err != nil {
			return Config{}, false, err
		}
		return cfg, true, nil
	}
	saved, found, err := LoadConfig(configPath)
	if err != nil {
		return Config{}, false, err
	}
	if found {
		return saved, true, nil
	}
	return Config{}, false, nil
}
