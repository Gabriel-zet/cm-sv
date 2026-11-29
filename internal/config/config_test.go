package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write temp config: %v", err)
	}
	return path
}

func TestLoadAppliesDefaultsAndValidates(t *testing.T) {
	path := writeTempConfig(t, `{
		"camera": {"rtsp": "rtsp://user_test:pass_test@192.0.2.10:554/stream"},
		"storage": {"path": "/tmp/cm-sv-test"},
		"wake_mac": "aa:bb:cc:dd:ee:ff",
		"auth": {"username": "admin", "password_hash": "pbkdf2$100000$00$00"}
	}`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Storage.MaxUsage != 50 || cfg.Storage.TargetLow != 40 || cfg.Storage.SegmentMin != 10 {
		t.Errorf("unexpected storage defaults: %+v", cfg.Storage)
	}
	if cfg.Server.Port != 8080 {
		t.Errorf("expected default port 8080, got %d", cfg.Server.Port)
	}
	if cfg.Camera.Name != "camera-01" {
		t.Errorf("expected default camera name camera-01, got %q", cfg.Camera.Name)
	}
}

func TestLoadRejectsInvalidConfigsWithoutLeakingRTSP(t *testing.T) {
	cases := []struct {
		name string
		json string
	}{
		{
			name: "missing_storage_path",
			json: `{"camera": {"rtsp": "rtsp://user_test:pass_test@192.0.2.10:554/stream"}}`,
		},
		{
			name: "target_low_ge_max_usage",
			json: `{"storage": {"path": "/tmp/x", "max_usage": 50, "target_low": 50}}`,
		},
		{
			name: "port_out_of_range",
			json: `{"storage": {"path": "/tmp/x"}, "server": {"port": 70000}}`,
		},
		{
			name: "invalid_segment_minutes",
			json: `{"storage": {"path": "/tmp/x", "segment_minutes": -5}}`,
		},
		{
			name: "invalid_rtsp_scheme",
			json: `{"camera": {"rtsp": "http://user_test:pass_test@192.0.2.10:80/stream"}, "storage": {"path": "/tmp/x"}}`,
		},
		{
			name: "invalid_wake_mac",
			json: `{"storage": {"path": "/tmp/x"}, "wake_mac": "not-a-mac"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempConfig(t, tc.json)
			_, err := Load(path)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if strings.Contains(err.Error(), "pass_test") || strings.Contains(err.Error(), "192.0.2.10") {
				t.Fatalf("validation error leaked RTSP credentials/IP: %v", err)
			}
		})
	}
}
