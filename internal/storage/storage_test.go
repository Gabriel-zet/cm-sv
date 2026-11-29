package storage

import (
	"os"
	"path/filepath"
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
