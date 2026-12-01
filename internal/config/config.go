// Package config loads the svod.yaml configuration file.
package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Config holds the settings loaded from svod.yaml.
type Config struct {
	URL       string   `yaml:"url"`
	Space     string   `yaml:"space"`
	RootPage  int64    `yaml:"root_page"`
	DocsDir   string   `yaml:"docs_dir"`
	Exclude   []string `yaml:"exclude"`
	CAFile    string   `yaml:"ca_file"`
	StateFile string   `yaml:"state_file"`

	// Dir is the directory the config file was loaded from; used to
	// resolve relative paths. Filled by Load.
	Dir string `yaml:"-"`
}

// Default returns the configuration defaults.
func Default() *Config {
	return &Config{
		DocsDir:   "docs",
		StateFile: "svod.state.json",
	}
}

// Load reads the configuration from path and applies defaults.
// Environment overrides: SVOD_CA replaces ca_file.
func Load(path string) (*Config, error) {
	cfg := Default()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if cfg.DocsDir == "" {
		cfg.DocsDir = "docs"
	}
	if cfg.StateFile == "" {
		cfg.StateFile = "svod.state.json"
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	cfg.Dir = filepath.Dir(abs)
	if ca := os.Getenv("SVOD_CA"); ca != "" {
		cfg.CAFile = ca
	} else if cfg.CAFile != "" && !filepath.IsAbs(cfg.CAFile) {
		cfg.CAFile = filepath.Join(cfg.Dir, cfg.CAFile)
	}
	return cfg, nil
}

// DocsPath returns the absolute documentation root.
func (c *Config) DocsPath() string {
	if filepath.IsAbs(c.DocsDir) {
		return c.DocsDir
	}
	return filepath.Join(c.Dir, c.DocsDir)
}

// StatePath returns the absolute state file path.
func (c *Config) StatePath() string {
	if filepath.IsAbs(c.StateFile) {
		return c.StateFile
	}
	return filepath.Join(c.Dir, c.StateFile)
}

// ValidatePush checks the fields required for network operations.
func (c *Config) ValidatePush() error {
	if c.URL == "" {
		return fmt.Errorf("config: url is required for push")
	}
	if c.Space == "" {
		return fmt.Errorf("config: space is required for push")
	}
	return nil
}
