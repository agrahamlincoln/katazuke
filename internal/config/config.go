// Package config handles loading and validating katazuke configuration
// from files, environment variables, and CLI flag overrides.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

// SyncConfig holds configuration for the sync command.
type SyncConfig struct {
	Strategy           string `yaml:"strategy"`             // "rebase", "merge", or "ff-only"
	SkipDirty          bool   `yaml:"skip_dirty"`           // skip dirty repos without merge-tree check
	AutoStash          bool   `yaml:"auto_stash"`           // attempt stash/pop for dirty repos
	SwitchMergedBranch bool   `yaml:"switch_merged_branch"` // auto-switch repos on merged branches to default
	// Deprecated: Use the top-level Workers field in Config instead.
	Workers int `yaml:"workers"`
}

// Config holds all katazuke configuration.
type Config struct {
	ProjectsDir        string     `yaml:"projects_dir"`
	StaleThresholdDays int        `yaml:"stale_threshold_days"`
	GithubToken        string     `yaml:"github_token"`
	ExcludePatterns    []string   `yaml:"exclude_patterns"`
	Workers            int        `yaml:"workers"` // parallel worker count for all commands
	Sync               SyncConfig `yaml:"sync"`
}

// Defaults returns a Config with default values.
func Defaults() Config {
	home, _ := os.UserHomeDir()
	return Config{
		ProjectsDir:        filepath.Join(home, "projects"),
		StaleThresholdDays: 30,
		ExcludePatterns:    []string{".archive", "vendor"},
		Workers:            min(4, runtime.NumCPU()),
		Sync: SyncConfig{
			Strategy:           "rebase",
			SkipDirty:          false,
			AutoStash:          true,
			SwitchMergedBranch: true,
		},
	}
}

// Load reads configuration from the config file and environment variables.
// Values are layered: defaults < config file < environment variables.
func Load() (Config, error) {
	cfg := Defaults()
	defaultWorkers := cfg.Workers

	if err := loadFile(&cfg); err != nil {
		return cfg, err
	}

	// Migrate deprecated sync.workers from config file to top-level.
	// Sync.Workers defaults to 0, so any non-zero value was set in the file.
	// Only promote when top-level workers wasn't also explicitly changed.
	// Limitation: if the user explicitly sets workers to the default value
	// AND sets sync.workers to something different, sync.workers wins.
	if cfg.Sync.Workers > 0 && cfg.Workers == defaultWorkers {
		cfg.Workers = cfg.Sync.Workers
	}

	applyEnv(&cfg)

	if !isValidStrategy(cfg.Sync.Strategy) {
		return cfg, fmt.Errorf("invalid sync strategy %q (valid: rebase, merge, ff-only)", cfg.Sync.Strategy)
	}

	return cfg, nil
}

func isValidStrategy(s string) bool {
	switch s {
	case "rebase", "merge", "ff-only":
		return true
	}
	return false
}

// configPath returns the path to the config file.
func configPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "katazuke", "config.yaml")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "katazuke", "config.yaml")
}

func loadFile(cfg *Config) error {
	path := filepath.Clean(configPath())
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // no config file is fine
	}
	if err != nil {
		return fmt.Errorf("reading config %s: %w", path, err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return nil
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parsing config %s: %w", path, err)
	}

	// Expand ~ in projects_dir.
	cfg.ProjectsDir = ExpandHome(cfg.ProjectsDir)
	return nil
}

func applyEnv(cfg *Config) {
	if v := os.Getenv("KATAZUKE_PROJECTS_DIR"); v != "" {
		cfg.ProjectsDir = ExpandHome(v)
	}
	envPositiveInt("KATAZUKE_STALE_THRESHOLD_DAYS", &cfg.StaleThresholdDays)

	// KATAZUKE_GITHUB_TOKEN overrides the config file; the generic token
	// variables only fill in when no token is configured.
	envString("KATAZUKE_GITHUB_TOKEN", &cfg.GithubToken)
	for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if cfg.GithubToken == "" {
			envString(name, &cfg.GithubToken)
		}
	}

	envString("KATAZUKE_SYNC_STRATEGY", &cfg.Sync.Strategy)
	envBool("KATAZUKE_SYNC_SKIP_DIRTY", &cfg.Sync.SkipDirty)
	envBool("KATAZUKE_SYNC_AUTO_STASH", &cfg.Sync.AutoStash)
	envBool("KATAZUKE_SYNC_SWITCH_MERGED_BRANCH", &cfg.Sync.SwitchMergedBranch)
	if envPositiveInt("KATAZUKE_SYNC_WORKERS", &cfg.Sync.Workers) {
		cfg.Workers = cfg.Sync.Workers // backward compat: promote to top-level
	}
	envPositiveInt("KATAZUKE_WORKERS", &cfg.Workers)
}

// envString sets *dst to the named variable when it is non-empty.
func envString(name string, dst *string) {
	if v := os.Getenv(name); v != "" {
		*dst = v
	}
}

// envBool sets *dst when the named variable parses as a bool. Invalid
// values are ignored, leaving the file or default value in place.
func envBool(name string, dst *bool) {
	if b, err := strconv.ParseBool(os.Getenv(name)); err == nil {
		*dst = b
	}
}

// envPositiveInt sets *dst when the named variable is a positive integer
// and reports whether it did. Other values are ignored.
func envPositiveInt(name string, dst *int) bool {
	n, err := strconv.Atoi(os.Getenv(name))
	if err != nil || n <= 0 {
		return false
	}
	*dst = n
	return true
}

// ExpandHome replaces a leading ~/ in path with the user's home directory.
func ExpandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return path
		}
		return filepath.Join(home, path[2:])
	}
	return path
}
