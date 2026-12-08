package camera

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"camera-server/internal/config"
	"camera-server/internal/database"
)

func boolPtr(v bool) *bool { return &v }

func setupFakeFFmpeg(t *testing.T, script string) {
	t.Helper()
	binDir := t.TempDir()
	ffmpegPath := filepath.Join(binDir, "ffmpeg")
	if err := os.WriteFile(ffmpegPath, []byte(script), 0755); err != nil {
		t.Fatalf("failed to write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func readPIDs(pidFile string) []int {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return nil
	}
	var pids []int
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if pid, err := strconv.Atoi(line); err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids
}

func TestManagerStartsOnlyEnabledRTSPPullCameras(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "ffmpeg.pids")
	t.Cleanup(func() {
		for _, pid := range readPIDs(pidFile) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	script := fmt.Sprintf(`#!/bin/sh
echo $$ >> %q
sleep 30
`, pidFile)
	setupFakeFFmpeg(t, script)

	db, err := database.Open(filepath.Join(tmpDir, "camera.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	cfg := &config.Config{
		Storage: config.StorageConfig{Path: tmpDir, MaxUsage: 50, TargetLow: 40, SegmentMin: 10},
		Cameras: []config.CameraConfig{
			{ID: "cam1", Name: "Cam 1", Enabled: boolPtr(true), Mode: config.CameraModeRTSPPull, RTSP: "rtsp://u:p@192.0.2.10:554/1", QuotaPct: 50},
			{ID: "cam2", Name: "Cam 2", Enabled: boolPtr(false), Mode: config.CameraModeRTSPPull, RTSP: "rtsp://u:p@192.0.2.11:554/2", QuotaPct: 25},
			{ID: "cam3", Name: "Cam 3", Enabled: boolPtr(false), Mode: config.CameraModePushIngest, QuotaPct: 25},
		},
	}
	cfg.Normalize()

	mgr, err := NewManager(cfg, db, filepath.Join(tmpDir, "recordings"), filepath.Join(tmpDir, "hls"), filepath.Join(tmpDir, "logs"))
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	t.Cleanup(mgr.StopAll)

	mgr.StartAll()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(readPIDs(pidFile)) >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)

	pids := readPIDs(pidFile)
	if len(pids) != 1 {
		t.Fatalf("expected exactly 1 ffmpeg process for enabled rtsp_pull camera, got %d (%v)", len(pids), pids)
	}

	rt1, ok := mgr.Get("cam1")
	if !ok {
		t.Fatalf("expected cam1 runtime")
	}
	updated := rt1.Settings
	updated.Enabled = false
	if _, err := mgr.ApplySettings("cam1", updated); err != nil {
		t.Fatalf("ApplySettings disabling cam1 failed: %v", err)
	}

	if err := syscall.Kill(pids[0], 0); err == nil {
		t.Errorf("expected cam1 ffmpeg (pid=%d) to terminate when disabled via ApplySettings", pids[0])
	}
}

func TestManagerRejectsEnablingPushIngestWithoutTokenHash(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := database.Open(filepath.Join(tmpDir, "camera.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	cfg := &config.Config{
		Storage: config.StorageConfig{Path: tmpDir, MaxUsage: 50, TargetLow: 40, SegmentMin: 10},
		Cameras: []config.CameraConfig{
			{ID: "cam-push", Name: "Push", Enabled: boolPtr(false), Mode: config.CameraModePushIngest, QuotaPct: 50},
		},
	}
	cfg.Normalize()

	mgr, err := NewManager(cfg, db, filepath.Join(tmpDir, "recordings"), filepath.Join(tmpDir, "hls"), filepath.Join(tmpDir, "logs"))
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	rt, _ := mgr.Get("cam-push")
	updated := rt.Settings
	updated.Enabled = true
	if _, err := mgr.ApplySettings("cam-push", updated); err == nil {
		t.Fatalf("expected ApplySettings to reject enabling push_ingest camera without ingest_token_hash")
	}
}

func TestManagerRejectsQuotaSumOver100(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := database.Open(filepath.Join(tmpDir, "camera.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	cfg := &config.Config{
		Storage: config.StorageConfig{Path: tmpDir, MaxUsage: 50, TargetLow: 40, SegmentMin: 10},
		Cameras: []config.CameraConfig{
			{ID: "cam1", Name: "Cam 1", Enabled: boolPtr(true), Mode: config.CameraModeRTSPPull, RTSP: "rtsp://u:p@192.0.2.10:554/1", QuotaPct: 60},
			{ID: "cam2", Name: "Cam 2", Enabled: boolPtr(false), Mode: config.CameraModePushIngest, QuotaPct: 30},
		},
	}
	cfg.Normalize()

	mgr, err := NewManager(cfg, db, filepath.Join(tmpDir, "recordings"), filepath.Join(tmpDir, "hls"), filepath.Join(tmpDir, "logs"))
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	rt2, _ := mgr.Get("cam2")
	updated := rt2.Settings
	updated.QuotaPct = 45 // 60 + 45 = 105 > 100
	if _, err := mgr.ApplySettings("cam2", updated); err == nil {
		t.Fatalf("expected ApplySettings to reject quota sum > 100%%")
	}
}
