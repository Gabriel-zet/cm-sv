package storage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"camera-server/internal/database"
)

func setupFakeFFprobe(t *testing.T, script string) {
	t.Helper()
	binDir := t.TempDir()
	ffprobePath := filepath.Join(binDir, "ffprobe")
	if err := os.WriteFile(ffprobePath, []byte(script), 0755); err != nil {
		t.Fatalf("failed to write fake ffprobe: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestIndexOnceSkipsUnfinalizedRecentMP4(t *testing.T) {
	script := `#!/bin/sh
for last; do :; done
if grep -q "VALID_MOOV" "$last" 2>/dev/null; then
  printf '{"format":{"duration":"42.5"}}\n'
  exit 0
fi
exit 1
`
	setupFakeFFprobe(t, script)

	videoDir := t.TempDir()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	m := New(videoDir, db, 80, 60, 10)
	past := time.Now().Add(-30 * time.Second)

	unfinalizedName := "2026-11-29_01-00-00.mp4"
	unfinalizedPath := filepath.Join(videoDir, unfinalizedName)
	if err := os.WriteFile(unfinalizedPath, []byte("ftypisom"), 0644); err != nil {
		t.Fatalf("WriteFile unfinalized failed: %v", err)
	}
	if err := os.Chtimes(unfinalizedPath, past, past); err != nil {
		t.Fatalf("Chtimes unfinalized failed: %v", err)
	}

	validName := "2026-11-29_01-10-00.mp4"
	validPath := filepath.Join(videoDir, validName)
	if err := os.WriteFile(validPath, []byte("ftypisomVALID_MOOV"), 0644); err != nil {
		t.Fatalf("WriteFile valid failed: %v", err)
	}
	if err := os.Chtimes(validPath, past, past); err != nil {
		t.Fatalf("Chtimes valid failed: %v", err)
	}

	m.indexOnce()

	exists, err := db.ExistsByFilename(unfinalizedName)
	if err != nil {
		t.Fatalf("ExistsByFilename failed: %v", err)
	}
	if exists {
		t.Errorf("expected unfinalized recent MP4 %s (ffprobe failed) NOT to be indexed prematurely", unfinalizedName)
	}

	v, err := db.GetVideoByFilename(validName)
	if err != nil {
		t.Fatalf("expected valid MP4 %s to be indexed, got error: %v", validName, err)
	}
	if v.Duration <= 0 {
		t.Errorf("expected valid MP4 %s to have Duration > 0, got %d", validName, v.Duration)
	}
}

func TestIndexOnceMarksMissingFilesDeleted(t *testing.T) {
	script := `#!/bin/sh
printf '{"format":{"duration":"15.0"}}\n'
exit 0
`
	setupFakeFFprobe(t, script)

	videoDir := t.TempDir()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	m := New(videoDir, db, 80, 60, 10)
	past := time.Now().Add(-30 * time.Second)

	name := "2026-11-29_02-00-00.mp4"
	fullPath := filepath.Join(videoDir, name)
	if err := os.WriteFile(fullPath, []byte("ftypisomVALID_MOOV"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := os.Chtimes(fullPath, past, past); err != nil {
		t.Fatalf("Chtimes failed: %v", err)
	}

	m.indexOnce()

	videos, err := db.ListVideos(10, 0)
	if err != nil {
		t.Fatalf("ListVideos failed: %v", err)
	}
	if len(videos) != 1 {
		t.Fatalf("expected 1 indexed video before deletion, got %d", len(videos))
	}

	if err := os.Remove(fullPath); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}

	m.indexOnce()

	videosAfter, err := db.ListVideos(10, 0)
	if err != nil {
		t.Fatalf("ListVideos after remove failed: %v", err)
	}
	if len(videosAfter) != 0 {
		t.Fatalf("expected missing file %s to be reconciled as deleted (0 videos in ListVideos), got %d: %+v", name, len(videosAfter), videosAfter)
	}
}

func TestIndexOnceIndexesLegacyRootAndPerCameraSubdirs(t *testing.T) {
	script := `#!/bin/sh
printf '{"format":{"duration":"20.0"}}\n'
exit 0
`
	setupFakeFFprobe(t, script)

	videoDir := t.TempDir()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	m := New(videoDir, db, 80, 60, 10)
	past := time.Now().Add(-30 * time.Second)

	legacyName := "2026-11-29_01-00-00.mp4"
	legacyPath := filepath.Join(videoDir, legacyName)
	if err := os.WriteFile(legacyPath, []byte("ftypisomVALID_MOOV"), 0644); err != nil {
		t.Fatalf("WriteFile legacy failed: %v", err)
	}
	if err := os.Chtimes(legacyPath, past, past); err != nil {
		t.Fatalf("Chtimes legacy failed: %v", err)
	}

	cam2Dir := filepath.Join(videoDir, "camera-02")
	if err := os.MkdirAll(cam2Dir, 0755); err != nil {
		t.Fatalf("MkdirAll cam2 failed: %v", err)
	}
	cam2Name := "camera-02_2026-11-29_01-10-00.mp4"
	cam2Path := filepath.Join(cam2Dir, cam2Name)
	if err := os.WriteFile(cam2Path, []byte("ftypisomVALID_MOOV"), 0644); err != nil {
		t.Fatalf("WriteFile cam2 failed: %v", err)
	}
	if err := os.Chtimes(cam2Path, past, past); err != nil {
		t.Fatalf("Chtimes cam2 failed: %v", err)
	}

	m.indexOnce()

	vLegacy, err := db.GetVideoByFilename(legacyName)
	if err != nil {
		t.Fatalf("GetVideoByFilename(%s) failed: %v", legacyName, err)
	}
	if vLegacy.CameraID != "camera-01" {
		t.Errorf("expected legacy video CameraID='camera-01', got %q", vLegacy.CameraID)
	}

	vCam2, err := db.GetVideoByFilename(cam2Name)
	if err != nil {
		t.Fatalf("GetVideoByFilename(%s) failed: %v", cam2Name, err)
	}
	if vCam2.CameraID != "camera-02" {
		t.Errorf("expected cam2 video CameraID='camera-02', got %q", vCam2.CameraID)
	}
	expectedTS := time.Date(2026, 11, 29, 1, 10, 0, 0, time.Local)
	if !vCam2.CreatedAt.Equal(expectedTS) {
		t.Errorf("expected parsed CreatedAt=%v, got %v", expectedTS, vCam2.CreatedAt)
	}
}

func TestCleanupOnceRespectsGuaranteedCameraQuotas(t *testing.T) {
	videoDir := t.TempDir()
	db, err := database.Open(filepath.Join(t.TempDir(), "quota.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := db.SeedStorageSettings(database.StorageSettings{MaxUsage: 50, TargetLow: 40}); err != nil {
		t.Fatalf("SeedStorageSettings failed: %v", err)
	}
	if err := db.SeedCameraSettings(database.CameraSettings{CameraID: "camera-01", Name: "Cam 1", Enabled: true, QuotaPct: 50, SegmentMin: 10, OfflineAfterSeconds: 90}); err != nil {
		t.Fatalf("SeedCameraSettings cam1 failed: %v", err)
	}
	if err := db.SeedCameraSettings(database.CameraSettings{CameraID: "camera-02", Name: "Cam 2", Enabled: true, QuotaPct: 50, SegmentMin: 10, OfflineAfterSeconds: 90}); err != nil {
		t.Fatalf("SeedCameraSettings cam2 failed: %v", err)
	}

	t0 := time.Date(2026, 11, 29, 10, 0, 0, 0, time.Local)
	// camera-02 has an OLDER video (200B <= 250B guaranteed quota -> must be preserved)
	// camera-01 has two NEWER videos (200B + 200B = 400B > 250B guaranteed quota -> oldest of cam1 deleted)
	c2Path := filepath.Join(videoDir, "c2-old.mp4")
	c1OldPath := filepath.Join(videoDir, "c1-old.mp4")
	c1NewPath := filepath.Join(videoDir, "c1-new.mp4")
	for _, p := range []string{c2Path, c1OldPath, c1NewPath} {
		if err := os.WriteFile(p, make([]byte, 200), 0644); err != nil {
			t.Fatalf("WriteFile %s failed: %v", p, err)
		}
	}

	_, _ = db.InsertVideo(&database.Video{CameraID: "camera-02", Filename: "c2-old.mp4", Path: c2Path, CreatedAt: t0, Duration: 60, Size: 200, Status: "complete"})
	_, _ = db.InsertVideo(&database.Video{CameraID: "camera-01", Filename: "c1-old.mp4", Path: c1OldPath, CreatedAt: t0.Add(1 * time.Minute), Duration: 60, Size: 200, Status: "complete"})
	_, _ = db.InsertVideo(&database.Video{CameraID: "camera-01", Filename: "c1-new.mp4", Path: c1NewPath, CreatedAt: t0.Add(2 * time.Minute), Duration: 60, Size: 200, Status: "complete"})

	m := New(videoDir, db, 50, 40, 10)
	m.diskUsageFn = func() (DiskUsage, error) {
		bytesMap, err := db.TotalBytesByCamera()
		if err != nil {
			return DiskUsage{}, err
		}
		used := uint64(bytesMap["camera-01"] + bytesMap["camera-02"])
		total := uint64(1000)
		return DiskUsage{
			TotalBytes: total,
			UsedBytes:  used,
			FreeBytes:  total - used,
			UsedPct:    float64(used) / float64(total) * 100,
		}, nil
	}

	m.cleanupOnce()

	if _, err := db.GetVideoByFilename("c2-old.mp4"); err != nil {
		t.Errorf("expected camera-02 video under guaranteed quota to be preserved, got error: %v", err)
	}
	if _, err := db.GetVideoByFilename("c1-old.mp4"); err == nil {
		t.Errorf("expected over-quota camera-01 oldest video c1-old.mp4 to be deleted")
	}
	if _, err := db.GetVideoByFilename("c1-new.mp4"); err != nil {
		t.Errorf("expected camera-01 newer video c1-new.mp4 to remain (disk now at 40%% target_low), got error: %v", err)
	}
}

func TestCleanupOnceFallsBackGloballyWhenNoCameraOverQuota(t *testing.T) {
	videoDir := t.TempDir()
	db, err := database.Open(filepath.Join(t.TempDir(), "fallback.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	_ = db.SeedStorageSettings(database.StorageSettings{MaxUsage: 50, TargetLow: 40})
	_ = db.SeedCameraSettings(database.CameraSettings{CameraID: "camera-01", Name: "Cam 1", Enabled: true, QuotaPct: 50, SegmentMin: 10, OfflineAfterSeconds: 90})
	_ = db.SeedCameraSettings(database.CameraSettings{CameraID: "camera-02", Name: "Cam 2", Enabled: true, QuotaPct: 50, SegmentMin: 10, OfflineAfterSeconds: 90})

	t0 := time.Date(2026, 11, 29, 10, 0, 0, 0, time.Local)
	c2Path := filepath.Join(videoDir, "c2.mp4")
	c1Path := filepath.Join(videoDir, "c1.mp4")
	_ = os.WriteFile(c2Path, make([]byte, 150), 0644)
	_ = os.WriteFile(c1Path, make([]byte, 150), 0644)

	// Both cameras use 150B < 250B guaranteed quota, but external OS files take 300B -> total 600/1000 (60% > 50%)
	_, _ = db.InsertVideo(&database.Video{CameraID: "camera-02", Filename: "c2.mp4", Path: c2Path, CreatedAt: t0, Duration: 60, Size: 150, Status: "complete"})
	_, _ = db.InsertVideo(&database.Video{CameraID: "camera-01", Filename: "c1.mp4", Path: c1Path, CreatedAt: t0.Add(time.Minute), Duration: 60, Size: 150, Status: "complete"})

	m := New(videoDir, db, 50, 40, 10)
	m.diskUsageFn = func() (DiskUsage, error) {
		bytesMap, err := db.TotalBytesByCamera()
		if err != nil {
			return DiskUsage{}, err
		}
		used := uint64(300 + bytesMap["camera-01"] + bytesMap["camera-02"])
		total := uint64(1000)
		return DiskUsage{TotalBytes: total, UsedBytes: used, FreeBytes: total - used, UsedPct: float64(used) / float64(total) * 100}, nil
	}

	m.cleanupOnce()

	if _, err := db.GetVideoByFilename("c2.mp4"); err == nil {
		t.Errorf("expected global fallback to delete oldest video c2.mp4 when disk exceeds max_usage")
	}
}

func TestCleanupOnceUsesLiveSQLiteStorageSettings(t *testing.T) {
	videoDir := t.TempDir()
	db, err := database.Open(filepath.Join(t.TempDir(), "live_settings.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	_ = db.UpsertStorageSettings(database.StorageSettings{MaxUsage: 50, TargetLow: 40})
	vPath := filepath.Join(videoDir, "v1.mp4")
	_ = os.WriteFile(vPath, make([]byte, 200), 0644)
	_, _ = db.InsertVideo(&database.Video{CameraID: "camera-01", Filename: "v1.mp4", Path: vPath, CreatedAt: time.Now().Add(-time.Hour), Duration: 60, Size: 200, Status: "complete"})

	// Constructor has 90/80, but SQLite has 50/40 and disk is at 55%.
	m := New(videoDir, db, 90, 80, 10)
	m.diskUsageFn = func() (DiskUsage, error) {
		bytesMap, _ := db.TotalBytesByCamera()
		used := uint64(350 + bytesMap["camera-01"])
		total := uint64(1000)
		return DiskUsage{TotalBytes: total, UsedBytes: used, FreeBytes: total - used, UsedPct: float64(used) / float64(total) * 100}, nil
	}

	m.cleanupOnce()

	if _, err := db.GetVideoByFilename("v1.mp4"); err == nil {
		t.Errorf("expected cleanupOnce to use live SQLite storage settings (50/40) and delete v1.mp4")
	}
}

func TestIngestSegmentAtomicIdempotentAndValidated(t *testing.T) {
	script := `#!/bin/sh
for last; do :; done
if grep -q "VALID_MOOV" "$last" 2>/dev/null; then
  printf '{"format":{"duration":"120.5"}}\n'
  exit 0
fi
exit 1
`
	setupFakeFFprobe(t, script)

	videoDir := t.TempDir()
	db, err := database.Open(filepath.Join(t.TempDir(), "ingest.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	m := New(videoDir, db, 80, 60, 10)

	// Invalid filenames rejected before creating files
	for _, bad := range []string{"../evil.mp4", "sub/a.mp4", "clip.avi", ".hidden.mp4", ""} {
		if _, err := m.IngestSegment("cam-ext", bad, bytes.NewReader([]byte("VALID_MOOV")), 1024); !errors.Is(err, ErrInvalidFilename) {
			t.Errorf("IngestSegment(%q): expected ErrInvalidFilename, got %v", bad, err)
		}
	}

	// Empty body rejected
	if _, err := m.IngestSegment("cam-ext", "2026-12-08_15-00-00.mp4", bytes.NewReader(nil), 1024); !errors.Is(err, ErrEmptySegment) {
		t.Fatalf("expected ErrEmptySegment, got %v", err)
	}

	// Oversized payload rejected and no temp files left behind
	if _, err := m.IngestSegment("cam-ext", "2026-12-08_15-00-00.mp4", bytes.NewReader(make([]byte, 200)), 100); !errors.Is(err, ErrSegmentTooLarge) {
		t.Fatalf("expected ErrSegmentTooLarge, got %v", err)
	}

	// Corrupt MP4 rejected by ffprobe and leaves no .tmp or .mp4
	if _, err := m.IngestSegment("cam-ext", "2026-12-08_15-00-00.mp4", bytes.NewReader([]byte("CORRUPT_DATA")), 1024); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("expected ErrInvalidMedia, got %v", err)
	}
	camDir := filepath.Join(videoDir, "cam-ext")
	if entries, err := os.ReadDir(camDir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".ingest-") || strings.HasSuffix(e.Name(), ".mp4") {
				t.Fatalf("unexpected leftover file after failed ingest: %s", e.Name())
			}
		}
	}

	// Valid upload -> saved, indexed with cam-ext and Duration=120
	res, err := m.IngestSegment("cam-ext", "2026-12-08_15-00-00.mp4", bytes.NewReader([]byte("ftypisomVALID_MOOV")), 1024)
	if err != nil {
		t.Fatalf("IngestSegment valid failed: %v", err)
	}
	if res.Duplicate {
		t.Fatalf("expected Duplicate=false on first upload")
	}
	expectedPath := filepath.Join(camDir, "cam-ext_2026-12-08_15-00-00.mp4")
	if res.Video == nil || res.Video.Path != expectedPath || res.Video.CameraID != "cam-ext" || res.Video.Duration != 120 {
		t.Fatalf("unexpected ingested video: %+v", res.Video)
	}
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("expected file at %s: %v", expectedPath, err)
	}

	// Idempotent retry of same filename returns Duplicate=true and no second row
	retryRes, err := m.IngestSegment("cam-ext", "2026-12-08_15-00-00.mp4", bytes.NewReader([]byte("ftypisomVALID_MOOV")), 1024)
	if err != nil {
		t.Fatalf("IngestSegment retry failed: %v", err)
	}
	if !retryRes.Duplicate {
		t.Fatalf("expected Duplicate=true on retry")
	}
	listed, err := db.ListVideosByCamera("cam-ext", 10, 0)
	if err != nil || len(listed) != 1 {
		t.Fatalf("expected exactly 1 video row after retry, got %d (err=%v)", len(listed), err)
	}
}
