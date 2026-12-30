// config_test.go verifies credential precedence, validation, saved-config permissions, and XDG path resolution.
package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestResolveCredentialsPrefersEnvironment(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	if err := SaveConfig(configPath, Config{AppID: 111, APIHash: "saved-hash"}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	cfg, ok, err := ResolveCredentials(configPath, envFrom(map[string]string{
		"APP_ID":   " 222 ",
		"APP_HASH": " env-hash ",
	}))
	if err != nil || !ok {
		t.Fatalf("ResolveCredentials: ok=%v err=%v", ok, err)
	}
	if cfg.AppID != 222 || cfg.APIHash != "env-hash" {
		t.Errorf("config = %+v, want env credentials", cfg)
	}

	cfg, ok, err = ResolveCredentials(configPath, envFrom(nil))
	if err != nil || !ok {
		t.Fatalf("ResolveCredentials saved: ok=%v err=%v", ok, err)
	}
	if cfg.AppID != 111 || cfg.APIHash != "saved-hash" {
		t.Errorf("config = %+v, want saved credentials", cfg)
	}
}

func TestResolveCredentialsMissingConfigAsksWizard(t *testing.T) {
	cfg, ok, err := ResolveCredentials(filepath.Join(t.TempDir(), "missing.json"), envFrom(nil))
	if err != nil || ok {
		t.Fatalf("ResolveCredentials: cfg=%+v ok=%v err=%v, want ok=false nil err", cfg, ok, err)
	}
}

func TestResolveCredentialsRejectsBadEnvironment(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"only id", map[string]string{"APP_ID": "123"}, "set together"},
		{"only hash", map[string]string{"APP_HASH": "abc"}, "set together"},
		{"non-numeric id", map[string]string{"APP_ID": "abc", "APP_HASH": "h"}, "positive integer"},
		{"zero id", map[string]string{"APP_ID": "0", "APP_HASH": "h"}, "positive integer"},
		{"negative id", map[string]string{"APP_ID": "-5", "APP_HASH": "h"}, "positive integer"},
		{"blank hash", map[string]string{"APP_ID": "123", "APP_HASH": "   "}, "set together"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ok, err := ResolveCredentials(configPath, envFrom(tc.env))
			if err == nil || ok {
				t.Fatalf("ok=%v err=%v, want error", ok, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want containing %q", err, tc.want)
			}
		})
	}
}

func TestSaveAndLoadConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.json")
	if err := SaveConfig(path, Config{AppID: 12345, APIHash: "  abcdef  "}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("config permissions = %o, want 600", perm)
	}
	if _, err := os.Stat(path + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temp config file left behind: err=%v", err)
	}
	cfg, found, err := LoadConfig(path)
	if err != nil || !found {
		t.Fatalf("LoadConfig: found=%v err=%v", found, err)
	}
	if cfg.AppID != 12345 || cfg.APIHash != "abcdef" {
		t.Errorf("loaded config = %+v, want trimmed hash", cfg)
	}
}

func TestLoadConfigRejectsInvalidFiles(t *testing.T) {
	dir := t.TempDir()
	badJSON := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSON, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadConfig(badJSON); err == nil || !strings.Contains(err.Error(), "parse config") {
		t.Errorf("bad JSON error = %v, want parse error", err)
	}

	badValues := filepath.Join(dir, "values.json")
	if err := os.WriteFile(badValues, []byte(`{"app_id":0,"api_hash":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := ResolveCredentials(badValues, envFrom(nil))
	if err == nil || !strings.Contains(err.Error(), "invalid config") {
		t.Errorf("invalid saved config error = %v, want invalid config", err)
	}

	if err := SaveConfig(filepath.Join(dir, "x.json"), Config{AppID: 0, APIHash: "h"}); err == nil {
		t.Error("SaveConfig accepted app ID 0")
	}
	if err := SaveConfig(filepath.Join(dir, "y.json"), Config{AppID: 1, APIHash: "  "}); err == nil {
		t.Error("SaveConfig accepted blank API hash")
	}
}

func TestResolvePathsHonorsXDG(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "dat"))
	paths, err := ResolvePaths()
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	want := PathsFor(filepath.Join(home, "cfg", "teletui"), filepath.Join(home, "dat", "teletui"))
	if paths != want {
		t.Errorf("paths = %+v, want %+v", paths, want)
	}
	if paths.ConfigFile != filepath.Join(paths.ConfigDir, "config.json") ||
		paths.SessionFile != filepath.Join(paths.DataDir, "session.json") ||
		paths.PeersDB != filepath.Join(paths.DataDir, "peers.db") ||
		paths.LogFile != filepath.Join(paths.DataDir, "teletui.log") {
		t.Errorf("unexpected file layout: %+v", paths)
	}

	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	for _, dir := range []string{paths.ConfigDir, paths.DataDir} {
		info, serr := os.Stat(dir)
		if serr != nil || !info.IsDir() {
			t.Fatalf("directory %s missing: %v", dir, serr)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Errorf("directory %s permissions = %o, want 700", dir, perm)
		}
	}

	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	paths, err = ResolvePaths()
	if err != nil {
		t.Fatalf("ResolvePaths default: %v", err)
	}
	wantConfig := filepath.Join(home, ".config", "teletui")
	wantData := filepath.Join(home, ".local", "share", "teletui")
	if paths.ConfigDir != wantConfig || paths.DataDir != wantData {
		t.Errorf("default paths = %s / %s, want %s / %s", paths.ConfigDir, paths.DataDir, wantConfig, wantData)
	}
}
