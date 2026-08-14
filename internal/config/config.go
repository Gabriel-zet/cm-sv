package config

import (
	"encoding/json"
	"fmt"
	"os"
)

type CameraConfig struct {
	RTSP string `json:"rtsp"`
	Name string `json:"name"`
}

type StorageConfig struct {
	Path       string `json:"path"`
	MaxUsage   int    `json:"max_usage"`  // percentage, e.g.
	TargetLow  int    `json:"target_low"` // percentage to clean down to, e.g.
	SegmentMin int    `json:"segment_minutes"`
}

type ServerConfig struct {
	Port int `json:"port"`
}

type AuthConfig struct {
	Username      string `json:"username"`
	PasswordHash  string `json:"password_hash"` // bcrypt hash
	SessionSecret string `json:"session_secret"`
}

type Config struct {
	WakeMAC string        `json:"wake_mac"`
	Camera  CameraConfig  `json:"camera"`
	Storage StorageConfig `json:"storage"`
	Server  ServerConfig  `json:"server"`
	Auth    AuthConfig    `json:"auth"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("erro ao ler config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("erro ao decodificar config: %w", err)
	}

	// defaults
	if cfg.Storage.MaxUsage == 0 {
		cfg.Storage.MaxUsage = 50
	}
	if cfg.Storage.TargetLow == 0 {
		cfg.Storage.TargetLow = 40
	}
	if cfg.Storage.SegmentMin == 0 {
		cfg.Storage.SegmentMin = 10
	}
	if cfg.Server.Port == 0 {
		cfg.Server.Port = 8080
	}
	if cfg.Camera.Name == "" {
		cfg.Camera.Name = "camera-01"
	}

	return &cfg, nil
}
