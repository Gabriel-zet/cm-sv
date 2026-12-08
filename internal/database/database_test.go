package database

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestDatabaseCRUDAndDateFiltering(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	loc := time.FixedZone("BRT", -3*3600)

	// 22:30 -03:00 is 01:30 UTC the next day; date filtering must keep 2026-11-28.
	v1 := &Video{
		Filename:  "2026-11-28_22-30-00.mp4",
		Path:      "/videos/2026-11-28_22-30-00.mp4",
		CreatedAt: time.Date(2026, 11, 28, 22, 30, 0, 0, loc),
		Duration:  600,
		Size:      1000,
		Status:    "complete",
	}
	v2 := &Video{
		Filename:  "2026-11-29_10-00-00.mp4",
		Path:      "/videos/2026-11-29_10-00-00.mp4",
		CreatedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, loc),
		Duration:  600,
		Size:      3000,
		Status:    "complete",
	}
	v3 := &Video{
		Filename:  "2026-11-29_11-00-00.mp4",
		Path:      "/videos/2026-11-29_11-00-00.mp4",
		CreatedAt: time.Date(2026, 11, 29, 11, 0, 0, 0, loc),
		Duration:  300,
		Size:      2000,
		Status:    "complete",
	}

	var errInsert error
	if v1.ID, errInsert = db.InsertVideo(v1); errInsert != nil {
		t.Fatalf("InsertVideo v1 failed: %v", errInsert)
	}
	if v2.ID, errInsert = db.InsertVideo(v2); errInsert != nil {
		t.Fatalf("InsertVideo v2 failed: %v", errInsert)
	}
	if v3.ID, errInsert = db.InsertVideo(v3); errInsert != nil {
		t.Fatalf("InsertVideo v3 failed: %v", errInsert)
	}

	day28, err := db.ListVideosByDate("2026-11-28")
	if err != nil {
		t.Fatalf("ListVideosByDate 2026-11-28 failed: %v", err)
	}
	if len(day28) != 1 || day28[0].Filename != v1.Filename {
		t.Fatalf("expected [v1] for 2026-11-28, got %+v", day28)
	}

	day29, err := db.ListVideosByDate("2026-11-29")
	if err != nil {
		t.Fatalf("ListVideosByDate 2026-11-29 failed: %v", err)
	}
	if len(day29) != 2 || day29[0].Filename != v3.Filename || day29[1].Filename != v2.Filename {
		t.Fatalf("expected [v3, v2] for 2026-11-29, got %+v", day29)
	}

	dates, err := db.RecordingDates()
	if err != nil {
		t.Fatalf("RecordingDates failed: %v", err)
	}
	if len(dates) != 2 || dates[0] != "2026-11-29" || dates[1] != "2026-11-28" {
		t.Fatalf("expected dates [2026-11-29, 2026-11-28], got %v", dates)
	}

	latest, err := db.LatestVideo()
	if err != nil || latest == nil || latest.Filename != v3.Filename {
		t.Fatalf("expected LatestVideo=%s, got %+v (err=%v)", v3.Filename, latest, err)
	}

	oldest, err := db.OldestVideos(2)
	if err != nil {
		t.Fatalf("OldestVideos failed: %v", err)
	}
	if len(oldest) != 2 || oldest[0].Filename != v1.Filename || oldest[1].Filename != v2.Filename {
		t.Fatalf("expected OldestVideos=[v1, v2], got %+v", oldest)
	}

	avg, err := db.AverageRecentVideoSize(2)
	if err != nil {
		t.Fatalf("AverageRecentVideoSize failed: %v", err)
	}
	if avg != 2500 {
		t.Fatalf("expected AverageRecentVideoSize(2)=2500, got %v", avg)
	}

	if err := db.MarkDeleted(v3.ID); err != nil {
		t.Fatalf("MarkDeleted failed: %v", err)
	}

	latestAfter, err := db.LatestVideo()
	if err != nil || latestAfter == nil || latestAfter.Filename != v2.Filename {
		t.Fatalf("expected LatestVideo after delete=%s, got %+v (err=%v)", v2.Filename, latestAfter, err)
	}

	listed, err := db.ListVideos(10, 0)
	if err != nil {
		t.Fatalf("ListVideos failed: %v", err)
	}
	if len(listed) != 2 || listed[0].Filename != v2.Filename || listed[1].Filename != v1.Filename {
		t.Fatalf("expected ListVideos=[v2, v1] after MarkDeleted, got %+v", listed)
	}
}

func TestOpenMigratesLegacyVideosTableAddingCameraID(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	raw, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open legacy failed: %v", err)
	}
	legacySchema := `
	CREATE TABLE videos (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		filename TEXT NOT NULL UNIQUE,
		path TEXT NOT NULL,
		created_at DATETIME NOT NULL,
		duration INTEGER DEFAULT 0,
		size INTEGER DEFAULT 0,
		status TEXT DEFAULT 'complete'
	);
	INSERT INTO videos (filename, path, created_at, duration, size, status)
	VALUES ('2026-11-28_10-00-00.mp4', '/srv/camera/recordings/2026-11-28_10-00-00.mp4', '2026-11-28T10:00:00-03:00', 600, 12345, 'complete');
	`
	if _, err := raw.Exec(legacySchema); err != nil {
		raw.Close()
		t.Fatalf("Exec legacy schema failed: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw db failed: %v", err)
	}

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(legacy) failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	videos, err := db.ListVideos(10, 0)
	if err != nil {
		t.Fatalf("ListVideos failed: %v", err)
	}
	if len(videos) != 1 {
		t.Fatalf("expected 1 migrated video, got %d", len(videos))
	}
	if videos[0].CameraID != "camera-01" {
		t.Errorf("expected migrated video CameraID='camera-01', got %q", videos[0].CameraID)
	}
}

func TestMultiCameraVideoQueriesAndBytesByCamera(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "multicam.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	loc := time.FixedZone("BRT", -3*3600)
	entries := []*Video{
		{CameraID: "camera-01", Filename: "camera-01_2026-11-28_10-00-00.mp4", Path: "/v/c1-1.mp4", CreatedAt: time.Date(2026, 11, 28, 10, 0, 0, 0, loc), Duration: 600, Size: 100, Status: "complete"},
		{CameraID: "camera-01", Filename: "camera-01_2026-11-29_10-00-00.mp4", Path: "/v/c1-2.mp4", CreatedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, loc), Duration: 600, Size: 250, Status: "complete"},
		{CameraID: "camera-02", Filename: "camera-02_2026-11-29_11-00-00.mp4", Path: "/v/c2-1.mp4", CreatedAt: time.Date(2026, 11, 29, 11, 0, 0, 0, loc), Duration: 300, Size: 400, Status: "complete"},
		{CameraID: "camera-02", Filename: "camera-02_2026-11-29_12-00-00.mp4", Path: "/v/c2-del.mp4", CreatedAt: time.Date(2026, 11, 29, 12, 0, 0, 0, loc), Duration: 300, Size: 999, Status: "deleted"},
	}
	for _, v := range entries {
		if _, err := db.InsertVideo(v); err != nil {
			t.Fatalf("InsertVideo %s failed: %v", v.Filename, err)
		}
	}

	c2List, err := db.ListVideosByCamera("camera-02", 10, 0)
	if err != nil {
		t.Fatalf("ListVideosByCamera failed: %v", err)
	}
	if len(c2List) != 1 || c2List[0].Filename != "camera-02_2026-11-29_11-00-00.mp4" {
		t.Fatalf("unexpected ListVideosByCamera(camera-02): %+v", c2List)
	}

	c1Day28, err := db.ListVideosByCameraAndDate("camera-01", "2026-11-28")
	if err != nil {
		t.Fatalf("ListVideosByCameraAndDate failed: %v", err)
	}
	if len(c1Day28) != 1 || c1Day28[0].Filename != "camera-01_2026-11-28_10-00-00.mp4" {
		t.Fatalf("unexpected ListVideosByCameraAndDate: %+v", c1Day28)
	}

	c2Dates, err := db.RecordingDatesByCamera("camera-02")
	if err != nil {
		t.Fatalf("RecordingDatesByCamera failed: %v", err)
	}
	if len(c2Dates) != 1 || c2Dates[0] != "2026-11-29" {
		t.Fatalf("expected ['2026-11-29'] for camera-02, got %v", c2Dates)
	}

	latestC1, err := db.LatestVideoByCamera("camera-01")
	if err != nil || latestC1 == nil || latestC1.Filename != "camera-01_2026-11-29_10-00-00.mp4" {
		t.Fatalf("unexpected LatestVideoByCamera(camera-01): %+v (err=%v)", latestC1, err)
	}

	oldestC1, err := db.OldestVideosByCamera("camera-01", 1)
	if err != nil || len(oldestC1) != 1 || oldestC1[0].Filename != "camera-01_2026-11-28_10-00-00.mp4" {
		t.Fatalf("unexpected OldestVideosByCamera(camera-01): %+v (err=%v)", oldestC1, err)
	}

	bytesByCam, err := db.TotalBytesByCamera()
	if err != nil {
		t.Fatalf("TotalBytesByCamera failed: %v", err)
	}
	if bytesByCam["camera-01"] != 350 || bytesByCam["camera-02"] != 400 {
		t.Fatalf("unexpected TotalBytesByCamera: %+v", bytesByCam)
	}
}

func TestCameraAndStorageSettingsSeedAndUpsert(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	seed := CameraSettings{
		CameraID:            "camera-01",
		Name:                "Frente",
		Enabled:             true,
		QuotaPct:            60,
		SegmentMin:          10,
		OfflineAfterSeconds: 90,
	}
	if err := db.SeedCameraSettings(seed); err != nil {
		t.Fatalf("SeedCameraSettings failed: %v", err)
	}

	edited := seed
	edited.Name = "Frente Editada"
	edited.QuotaPct = 75
	edited.Enabled = false
	if err := db.UpsertCameraSettings(edited); err != nil {
		t.Fatalf("UpsertCameraSettings failed: %v", err)
	}

	// Re-seeding must NOT overwrite user edits persisted from the panel.
	if err := db.SeedCameraSettings(seed); err != nil {
		t.Fatalf("second SeedCameraSettings failed: %v", err)
	}

	got, err := db.GetCameraSettings("camera-01")
	if err != nil || got == nil {
		t.Fatalf("GetCameraSettings failed: %v", err)
	}
	if got.Name != "Frente Editada" || got.QuotaPct != 75 || got.Enabled {
		t.Fatalf("expected user edits to persist across SeedCameraSettings, got %+v", got)
	}

	if err := db.SeedStorageSettings(StorageSettings{MaxUsage: 50, TargetLow: 40}); err != nil {
		t.Fatalf("SeedStorageSettings failed: %v", err)
	}
	if err := db.UpsertStorageSettings(StorageSettings{MaxUsage: 70, TargetLow: 55}); err != nil {
		t.Fatalf("UpsertStorageSettings failed: %v", err)
	}
	if err := db.SeedStorageSettings(StorageSettings{MaxUsage: 50, TargetLow: 40}); err != nil {
		t.Fatalf("second SeedStorageSettings failed: %v", err)
	}

	gotStorage, err := db.GetStorageSettings()
	if err != nil || gotStorage == nil {
		t.Fatalf("GetStorageSettings failed: %v", err)
	}
	if gotStorage.MaxUsage != 70 || gotStorage.TargetLow != 55 {
		t.Fatalf("expected updated storage settings 70/55, got %+v", gotStorage)
	}
}

func TestRevokedSessionsLifecycle(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	revoked, err := db.IsSessionRevoked("unknown-jti")
	if err != nil || revoked {
		t.Fatalf("expected unknown jti not revoked, got revoked=%v err=%v", revoked, err)
	}

	if err := db.RevokeSession("jti-active", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("RevokeSession active failed: %v", err)
	}
	if err := db.RevokeSession("jti-expired", time.Now().Add(-time.Minute)); err != nil {
		t.Fatalf("RevokeSession expired failed: %v", err)
	}

	if ok, err := db.IsSessionRevoked("jti-active"); err != nil || !ok {
		t.Fatalf("expected jti-active to be revoked, got ok=%v err=%v", ok, err)
	}

	if err := db.PruneExpiredRevokedSessions(); err != nil {
		t.Fatalf("PruneExpiredRevokedSessions failed: %v", err)
	}
	if ok, err := db.IsSessionRevoked("jti-expired"); err != nil || ok {
		t.Fatalf("expected expired jti to be pruned, got ok=%v err=%v", ok, err)
	}
	if ok, err := db.IsSessionRevoked("jti-active"); err != nil || !ok {
		t.Fatalf("expected active jti to remain after prune, got ok=%v err=%v", ok, err)
	}
}
