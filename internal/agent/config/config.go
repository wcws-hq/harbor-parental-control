// Package config is the agent's persisted pairing identity.
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type Config struct {
	Server   string `json:"server"` // https://harbor.example.com (no trailing slash)
	DeviceID string `json:"deviceId"`
	Token    string `json:"token"`
}

const File = "config.json"

func Load(dir string) (*Config, error) {
	b, err := os.ReadFile(filepath.Join(dir, File))
	if err != nil {
		return nil, err
	}
	var c Config
	return &c, json.Unmarshal(b, &c)
}

func Save(dir string, c *Config) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp := filepath.Join(dir, File+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, File))
}
