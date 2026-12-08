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

func TestLoadNormalizesLegacySingleCamera(t *testing.T) {
	path := writeTempConfig(t, `{
		"camera": {"name": "garagem", "rtsp": "rtsp://user_test:pass_test@192.0.2.10:554/stream"},
		"storage": {"path": "/tmp/cm-sv-test"},
		"auth": {"username": "admin", "password_hash": "pbkdf2$100000$00$00"}
	}`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if len(cfg.Cameras) != 1 {
		t.Fatalf("expected 1 normalized camera, got %d", len(cfg.Cameras))
	}
	cam := cfg.Cameras[0]
	if cam.ID != DefaultCameraID {
		t.Errorf("expected ID %q, got %q", DefaultCameraID, cam.ID)
	}
	if cam.Name != "garagem" {
		t.Errorf("expected Name %q, got %q", "garagem", cam.Name)
	}
	if cam.Mode != CameraModeRTSPPull {
		t.Errorf("expected Mode %q, got %q", CameraModeRTSPPull, cam.Mode)
	}
	if !cam.IsEnabled() {
		t.Errorf("expected legacy camera to be enabled by default")
	}
}

func TestLoadMultiCameraAndPushIngestDefaults(t *testing.T) {
	path := writeTempConfig(t, `{
		"cameras": [
			{
				"id": "camera-01",
				"name": "Frente",
				"mode": "rtsp_pull",
				"rtsp": "rtsp://user_test:pass_test@192.0.2.10:554/stream",
				"quota_pct": 60
			},
			{
				"id": "camera-ext-01",
				"name": "Portao Externo",
				"enabled": false,
				"mode": "push_ingest",
				"quota_pct": 40
			}
		],
		"storage": {"path": "/tmp/cm-sv-test"},
		"auth": {"username": "admin", "password_hash": "pbkdf2$100000$00$00"}
	}`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if len(cfg.Cameras) != 2 {
		t.Fatalf("expected 2 cameras, got %d", len(cfg.Cameras))
	}

	def, ok := cfg.DefaultCamera()
	if !ok || def.ID != "camera-01" {
		t.Fatalf("expected DefaultCamera camera-01, got %+v (ok=%v)", def, ok)
	}

	ext, ok := cfg.CameraByID("camera-ext-01")
	if !ok {
		t.Fatalf("expected CameraByID(camera-ext-01) to find camera")
	}
	if ext.IsEnabled() {
		t.Errorf("expected camera-ext-01 to be disabled")
	}
	if ext.MaxSegmentMB != 256 {
		t.Errorf("expected default MaxSegmentMB=256, got %d", ext.MaxSegmentMB)
	}
	if ext.OfflineAfterSeconds != 90 {
		t.Errorf("expected default OfflineAfterSeconds=90, got %d", ext.OfflineAfterSeconds)
	}
}

func TestLoadRejectsInvalidMultiCameraConfigsWithoutLeakingSecrets(t *testing.T) {
	cases := []struct {
		name string
		json string
	}{
		{
			name: "duplicate_camera_ids",
			json: `{"storage":{"path":"/tmp/x"},"cameras":[{"id":"cam-1","rtsp":"rtsp://u:pass_test@192.0.2.10:554/a"},{"id":"cam-1","rtsp":"rtsp://u:pass_test@192.0.2.11:554/b"}]}`,
		},
		{
			name: "invalid_camera_id_path_traversal",
			json: `{"storage":{"path":"/tmp/x"},"cameras":[{"id":"../bad","rtsp":"rtsp://u:pass_test@192.0.2.10:554/a"}]}`,
		},
		{
			name: "invalid_camera_id_uppercase",
			json: `{"storage":{"path":"/tmp/x"},"cameras":[{"id":"CamUpper","rtsp":"rtsp://u:pass_test@192.0.2.10:554/a"}]}`,
		},
		{
			name: "unknown_mode",
			json: `{"storage":{"path":"/tmp/x"},"cameras":[{"id":"cam-1","mode":"ftp"}]}`,
		},
		{
			name: "enabled_push_ingest_without_token_hash",
			json: `{"storage":{"path":"/tmp/x"},"cameras":[{"id":"cam-ext","enabled":true,"mode":"push_ingest"}]}`,
		},
		{
			name: "negative_quota_pct",
			json: `{"storage":{"path":"/tmp/x"},"cameras":[{"id":"cam-1","rtsp":"rtsp://u:pass_test@192.0.2.10:554/a","quota_pct":-5}]}`,
		},
		{
			name: "quota_sum_over_100",
			json: `{"storage":{"path":"/tmp/x"},"cameras":[{"id":"cam-1","rtsp":"rtsp://u:pass_test@192.0.2.10:554/a","quota_pct":60},{"id":"cam-2","enabled":false,"mode":"push_ingest","quota_pct":50}]}`,
		},
		{
			name: "invalid_rtsp_in_cameras_array",
			json: `{"storage":{"path":"/tmp/x"},"cameras":[{"id":"cam-1","mode":"rtsp_pull","rtsp":"http://u:pass_test@192.0.2.10:80/a"}]}`,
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
