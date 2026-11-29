package database

import (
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
