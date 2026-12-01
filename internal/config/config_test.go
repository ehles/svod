package config_test

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/ehles/svod/internal/config"
)

func TestLoadCAFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "svod.yaml")
	relative := filepath.Join("certs", "ca.pem")
	absolute := filepath.Join(dir, "trusted.pem")
	for _, tc := range []struct {
		name, setting, override, want string
	}{
		{"relative to config", relative, "", filepath.Join(dir, relative)},
		{"absolute path", absolute, "", absolute},
		{"system roots", "", "", ""},
		{"environment override", relative, "override.pem", "override.pem"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SVOD_CA", tc.override)
			if err := os.WriteFile(path, []byte("ca_file: "+strconv.Quote(tc.setting)+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.CAFile != tc.want {
				t.Errorf("CAFile = %q, want %q", cfg.CAFile, tc.want)
			}
		})
	}
}
