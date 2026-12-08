package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
)

const (
	CameraModeRTSPPull   = "rtsp_pull"
	CameraModePushIngest = "push_ingest"
	DefaultCameraID      = "camera-01"

	defaultMaxSegmentMB        = 256
	defaultOfflineAfterSeconds = 90
)

var cameraIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type CameraConfig struct {
	ID                  string  `json:"id"`
	Name                string  `json:"name"`
	Enabled             *bool   `json:"enabled,omitempty"`
	Mode                string  `json:"mode,omitempty"`
	RTSP                string  `json:"rtsp,omitempty"`
	IngestTokenHash     string  `json:"ingest_token_hash,omitempty"`
	QuotaPct            float64 `json:"quota_pct,omitempty"`
	MaxSegmentMB        int     `json:"max_segment_mb,omitempty"`
	OfflineAfterSeconds int     `json:"offline_after_seconds,omitempty"`
}

func (c CameraConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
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
	WakeMAC string         `json:"wake_mac"`
	Camera  CameraConfig   `json:"camera"`
	Cameras []CameraConfig `json:"cameras,omitempty"`
	Storage StorageConfig  `json:"storage"`
	Server  ServerConfig   `json:"server"`
	Auth    AuthConfig     `json:"auth"`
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
	cfg.Normalize()

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("configuração inválida: %w", err)
	}

	return &cfg, nil
}

// Normalize converte o campo legado "camera" para "cameras[]" quando necessário e aplica defaults seguros.
func (c *Config) Normalize() {
	if len(c.Cameras) == 0 {
		legacy := c.Camera
		if strings.TrimSpace(legacy.ID) == "" {
			legacy.ID = DefaultCameraID
		}
		if strings.TrimSpace(legacy.Name) == "" {
			legacy.Name = DefaultCameraID
		}
		c.Cameras = []CameraConfig{legacy}
	}

	for i := range c.Cameras {
		cam := &c.Cameras[i]
		cam.ID = strings.TrimSpace(cam.ID)
		cam.Name = strings.TrimSpace(cam.Name)
		cam.Mode = strings.ToLower(strings.TrimSpace(cam.Mode))
		cam.RTSP = strings.TrimSpace(cam.RTSP)
		cam.IngestTokenHash = strings.TrimSpace(cam.IngestTokenHash)

		if cam.Name == "" {
			if cam.ID != "" {
				cam.Name = cam.ID
			} else {
				cam.Name = DefaultCameraID
			}
		}
		if cam.Mode == "" {
			cam.Mode = CameraModeRTSPPull
		}
		if cam.Enabled == nil {
			enabled := true
			cam.Enabled = &enabled
		}
		if cam.MaxSegmentMB == 0 {
			cam.MaxSegmentMB = defaultMaxSegmentMB
		}
		if cam.OfflineAfterSeconds == 0 {
			cam.OfflineAfterSeconds = defaultOfflineAfterSeconds
		}
	}

	if len(c.Cameras) > 0 {
		c.Camera = c.Cameras[0]
	}
}

func (c *Config) DefaultCamera() (CameraConfig, bool) {
	if len(c.Cameras) == 0 {
		if strings.TrimSpace(c.Camera.ID) == "" && strings.TrimSpace(c.Camera.RTSP) == "" && strings.TrimSpace(c.Camera.Name) == "" {
			return CameraConfig{}, false
		}
		cam := c.Camera
		if cam.ID == "" {
			cam.ID = DefaultCameraID
		}
		if cam.Mode == "" {
			cam.Mode = CameraModeRTSPPull
		}
		return cam, true
	}
	return c.Cameras[0], true
}

func (c *Config) CameraByID(id string) (CameraConfig, bool) {
	for _, cam := range c.Cameras {
		if cam.ID == id {
			return cam, true
		}
	}
	return CameraConfig{}, false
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

	if len(c.Cameras) == 0 {
		if err := validateRTSPURL(c.Camera.RTSP, "camera.rtsp"); err != nil {
			return err
		}
	} else {
		seen := make(map[string]struct{}, len(c.Cameras))
		totalQuota := 0.0
		for i, cam := range c.Cameras {
			if !cameraIDPattern.MatchString(cam.ID) {
				return fmt.Errorf("cameras[%d].id inválido (use apenas a-z, 0-9, '-' e '_')", i)
			}
			if _, dup := seen[cam.ID]; dup {
				return fmt.Errorf("cameras[%d].id duplicado: %q", i, cam.ID)
			}
			seen[cam.ID] = struct{}{}

			mode := cam.Mode
			if mode == "" {
				mode = CameraModeRTSPPull
			}
			if mode != CameraModeRTSPPull && mode != CameraModePushIngest {
				return fmt.Errorf("cameras[%d].mode inválido para %q (use %q ou %q)", i, cam.ID, CameraModeRTSPPull, CameraModePushIngest)
			}
			if cam.RTSP != "" {
				if err := validateRTSPURL(cam.RTSP, fmt.Sprintf("cameras[%d].rtsp", i)); err != nil {
					return err
				}
			}
			if mode == CameraModePushIngest && cam.IsEnabled() && strings.TrimSpace(cam.IngestTokenHash) == "" {
				return fmt.Errorf("câmera push_ingest %q habilitada requer ingest_token_hash", cam.ID)
			}
			if cam.MaxSegmentMB < 0 || cam.MaxSegmentMB > 4096 {
				return fmt.Errorf("cameras[%d].max_segment_mb deve estar entre 0 e 4096", i)
			}
			if cam.OfflineAfterSeconds < 0 || cam.OfflineAfterSeconds > 86400 {
				return fmt.Errorf("cameras[%d].offline_after_seconds deve estar entre 0 e 86400", i)
			}
			if cam.QuotaPct < 0 || cam.QuotaPct > 100 {
				return fmt.Errorf("cameras[%d].quota_pct deve estar entre 0 e 100", i)
			}
			totalQuota += cam.QuotaPct
		}
		if totalQuota > 100.0001 {
			return fmt.Errorf("soma de quota_pct das câmeras (%.1f%%) excede 100%%", totalQuota)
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

func validateRTSPURL(raw, fieldName string) error {
	rtsp := strings.TrimSpace(raw)
	if rtsp == "" {
		return nil
	}
	u, err := url.Parse(rtsp)
	if err != nil {
		return fmt.Errorf("%s deve ser uma URL rtsp:// ou rtsps:// válida", fieldName)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "rtsp" && scheme != "rtsps") || u.Host == "" {
		return fmt.Errorf("%s deve ser uma URL rtsp:// ou rtsps:// válida", fieldName)
	}
	return nil
}
