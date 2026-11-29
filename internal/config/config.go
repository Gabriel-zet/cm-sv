package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

type CameraConfig struct {
	RTSP string `json:"rtsp"`
	Name string `json:"name"`
}

type StorageConfig struct {
	Path       string `json:"path"`
	MaxUsage   int    `json:"max_usage"`  // percentage, e.g. 50
	TargetLow  int    `json:"target_low"` // percentage to clean down to, e.g. 40
	SegmentMin int    `json:"segment_minutes"`
}

type ServerConfig struct {
	Port int `json:"port"`
}

type AuthConfig struct {
	Username      string `json:"username"`
	PasswordHash  string `json:"password_hash"` // pbkdf2 hash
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

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("configuração inválida: %w", err)
	}

	return &cfg, nil
}

// Validate verifica invariantes operacionais da configuração sem expor credenciais ou URLs RTSP nos erros.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Storage.Path) == "" {
		return errors.New("storage.path é obrigatório")
	}
	if c.Storage.MaxUsage < 1 || c.Storage.MaxUsage > 99 {
		return fmt.Errorf("storage.max_usage deve estar entre 1 e 99 (recebido: %d)", c.Storage.MaxUsage)
	}
	if c.Storage.TargetLow < 1 || c.Storage.TargetLow > 99 {
		return fmt.Errorf("storage.target_low deve estar entre 1 e 99 (recebido: %d)", c.Storage.TargetLow)
	}
	if c.Storage.TargetLow >= c.Storage.MaxUsage {
		return fmt.Errorf("storage.target_low (%d) deve ser menor que storage.max_usage (%d)", c.Storage.TargetLow, c.Storage.MaxUsage)
	}
	if c.Storage.SegmentMin < 1 || c.Storage.SegmentMin > 1440 {
		return fmt.Errorf("storage.segment_minutes deve estar entre 1 e 1440 (recebido: %d)", c.Storage.SegmentMin)
	}
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port deve estar entre 1 e 65535 (recebido: %d)", c.Server.Port)
	}
	if rtsp := strings.TrimSpace(c.Camera.RTSP); rtsp != "" {
		u, err := url.Parse(rtsp)
		scheme := strings.ToLower(u.Scheme)
		if err != nil || (scheme != "rtsp" && scheme != "rtsps") || u.Host == "" {
			return errors.New("camera.rtsp deve ser uma URL rtsp:// ou rtsps:// válida")
		}
	}
	if mac := strings.TrimSpace(c.WakeMAC); mac != "" {
		hw, err := net.ParseMAC(mac)
		if err != nil || len(hw) != 6 {
			return errors.New("wake_mac deve ser um endereço MAC válido")
		}
	}
	return nil
}
