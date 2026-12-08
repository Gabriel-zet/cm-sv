package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"camera-server/internal/auth"
	"camera-server/internal/camera"
	"camera-server/internal/config"
	"camera-server/internal/database"
	"camera-server/internal/storage"
)

func boolPtrAPI(v bool) *bool { return &v }

func newTestMultiCamServer(t *testing.T) (*Server, *database.DB, *http.Cookie) {
	t.Helper()
	tmpDir := t.TempDir()
	recDir := filepath.Join(tmpDir, "recordings")
	hlsDir := filepath.Join(tmpDir, "hls")
	logsDir := filepath.Join(tmpDir, "logs")

	db, err := database.Open(filepath.Join(tmpDir, "camera.db"))
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	cfg := &config.Config{
		Storage: config.StorageConfig{Path: tmpDir, MaxUsage: 50, TargetLow: 40, SegmentMin: 10},
		Cameras: []config.CameraConfig{
			{
				ID:       "camera-01",
				Name:     "Frente",
				Enabled:  boolPtrAPI(true),
				Mode:     config.CameraModeRTSPPull,
				RTSP:     testCameraRTSP,
				QuotaPct: 60,
			},
			{
				ID:              "cam-push",
				Name:            "Portao Push",
				Enabled:         boolPtrAPI(false),
				Mode:            config.CameraModePushIngest,
				IngestTokenHash: "pbkdf2$100000$0011223344556677$00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
				QuotaPct:        30,
			},
		},
	}
	cfg.Normalize()
	_ = db.SeedStorageSettings(database.StorageSettings{MaxUsage: cfg.Storage.MaxUsage, TargetLow: cfg.Storage.TargetLow})

	st := storage.New(recDir, db, cfg.Storage.MaxUsage, cfg.Storage.TargetLow, cfg.Storage.SegmentMin)
	camMgr, err := camera.NewManager(cfg, db, recDir, hlsDir, logsDir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	t.Cleanup(camMgr.StopAll)

	hash, err := auth.HashPassword("test_pass")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	authMgr := auth.NewManager("test_user", hash)
	token, err := authMgr.Login("test_user", "test_pass")
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	cookie := &http.Cookie{Name: "camera_session", Value: token}

	srv := NewServerWithManager(cfg, db, st, camMgr, authMgr, t.TempDir())
	return srv, db, cookie
}

func TestCamerasListAndSettingsEndpoints(t *testing.T) {
	srv, db, cookie := newTestMultiCamServer(t)
	handler := srv.Routes()

	// Unauthenticated GET /api/cameras must return 401
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/cameras", nil)
	rrUnauth := httptest.NewRecorder()
	handler.ServeHTTP(rrUnauth, reqUnauth)
	if rrUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/cameras without cookie: expected 401, got %d", rrUnauth.Code)
	}

	// Authenticated GET /api/cameras must list both cameras without leaking secrets
	reqList := httptest.NewRequest(http.MethodGet, "/api/cameras", nil)
	reqList.AddCookie(cookie)
	rrList := httptest.NewRecorder()
	handler.ServeHTTP(rrList, reqList)
	if rrList.Code != http.StatusOK {
		t.Fatalf("GET /api/cameras: expected 200, got %d (body=%q)", rrList.Code, rrList.Body.String())
	}
	rawBody := rrList.Body.String()
	if strings.Contains(rawBody, "pass_test") || strings.Contains(rawBody, "192.0.2.10") || strings.Contains(rawBody, "0011223344556677") {
		t.Fatalf("GET /api/cameras leaked secrets/RTSP/token_hash: %s", rawBody)
	}

	var cams []camera.CameraSummary
	if err := json.Unmarshal(rrList.Body.Bytes(), &cams); err != nil {
		t.Fatalf("invalid JSON from /api/cameras: %v", err)
	}
	if len(cams) != 2 {
		t.Fatalf("expected 2 cameras, got %d", len(cams))
	}

	// PUT /api/cameras/cam-push/settings valid update
	putPayload := `{"name":"Portao Editado","enabled":true,"quota_pct":35,"segment_minutes":5,"offline_after_seconds":120}`
	reqPut := httptest.NewRequest(http.MethodPut, "/api/cameras/cam-push/settings", bytes.NewBufferString(putPayload))
	reqPut.AddCookie(cookie)
	rrPut := httptest.NewRecorder()
	handler.ServeHTTP(rrPut, reqPut)
	if rrPut.Code != http.StatusOK {
		t.Fatalf("PUT /api/cameras/cam-push/settings: expected 200, got %d (body=%q)", rrPut.Code, rrPut.Body.String())
	}

	reqGetSet := httptest.NewRequest(http.MethodGet, "/api/cameras/cam-push/settings", nil)
	reqGetSet.AddCookie(cookie)
	rrGetSet := httptest.NewRecorder()
	handler.ServeHTTP(rrGetSet, reqGetSet)
	if rrGetSet.Code != http.StatusOK {
		t.Fatalf("GET /api/cameras/cam-push/settings: expected 200, got %d", rrGetSet.Code)
	}
	var gotCamSet database.CameraSettings
	if err := json.Unmarshal(rrGetSet.Body.Bytes(), &gotCamSet); err != nil {
		t.Fatalf("invalid camera settings JSON: %v", err)
	}
	if gotCamSet.Name != "Portao Editado" || !gotCamSet.Enabled || gotCamSet.QuotaPct != 35 || gotCamSet.SegmentMin != 5 || gotCamSet.OfflineAfterSeconds != 120 {
		t.Fatalf("unexpected persisted camera settings: %+v", gotCamSet)
	}

	// Invalid PUT: quota sum > 100 (60 + 50 = 110) -> 400
	reqBadQuota := httptest.NewRequest(http.MethodPut, "/api/cameras/cam-push/settings", bytes.NewBufferString(`{"name":"X","enabled":true,"quota_pct":50,"segment_minutes":5,"offline_after_seconds":90}`))
	reqBadQuota.AddCookie(cookie)
	rrBadQuota := httptest.NewRecorder()
	handler.ServeHTTP(rrBadQuota, reqBadQuota)
	if rrBadQuota.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for quota sum > 100, got %d (body=%q)", rrBadQuota.Code, rrBadQuota.Body.String())
	}

	// Unknown camera -> 404
	reqUnknown := httptest.NewRequest(http.MethodGet, "/api/cameras/nope/settings", nil)
	reqUnknown.AddCookie(cookie)
	rrUnknown := httptest.NewRecorder()
	handler.ServeHTTP(rrUnknown, reqUnknown)
	if rrUnknown.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown camera, got %d", rrUnknown.Code)
	}

	// PUT /api/storage/settings valid and invalid
	reqStorePut := httptest.NewRequest(http.MethodPut, "/api/storage/settings", bytes.NewBufferString(`{"max_usage":75,"target_low":60}`))
	reqStorePut.AddCookie(cookie)
	rrStorePut := httptest.NewRecorder()
	handler.ServeHTTP(rrStorePut, reqStorePut)
	if rrStorePut.Code != http.StatusOK {
		t.Fatalf("PUT /api/storage/settings: expected 200, got %d (body=%q)", rrStorePut.Code, rrStorePut.Body.String())
	}

	reqStoreGet := httptest.NewRequest(http.MethodGet, "/api/storage/settings", nil)
	reqStoreGet.AddCookie(cookie)
	rrStoreGet := httptest.NewRecorder()
	handler.ServeHTTP(rrStoreGet, reqStoreGet)
	if rrStoreGet.Code != http.StatusOK {
		t.Fatalf("GET /api/storage/settings: expected 200, got %d", rrStoreGet.Code)
	}
	var gotStore database.StorageSettings
	_ = json.Unmarshal(rrStoreGet.Body.Bytes(), &gotStore)
	if gotStore.MaxUsage != 75 || gotStore.TargetLow != 60 {
		t.Fatalf("unexpected storage settings: %+v", gotStore)
	}

	reqStoreBad := httptest.NewRequest(http.MethodPut, "/api/storage/settings", bytes.NewBufferString(`{"max_usage":50,"target_low":50}`))
	reqStoreBad.AddCookie(cookie)
	rrStoreBad := httptest.NewRecorder()
	handler.ServeHTTP(rrStoreBad, reqStoreBad)
	if rrStoreBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when target_low >= max_usage, got %d", rrStoreBad.Code)
	}

	// Videos and dates filtering by camera_id
	loc := time.FixedZone("BRT", -3*3600)
	_, _ = db.InsertVideo(&database.Video{CameraID: "camera-01", Filename: "camera-01_2026-11-28_10-00-00.mp4", Path: "/tmp/a.mp4", CreatedAt: time.Date(2026, 11, 28, 10, 0, 0, 0, loc), Duration: 60, Size: 100, Status: "complete"})
	_, _ = db.InsertVideo(&database.Video{CameraID: "cam-push", Filename: "cam-push_2026-11-29_10-00-00.mp4", Path: "/tmp/b.mp4", CreatedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, loc), Duration: 60, Size: 100, Status: "complete"})

	reqVids := httptest.NewRequest(http.MethodGet, "/api/videos?camera_id=cam-push", nil)
	reqVids.AddCookie(cookie)
	rrVids := httptest.NewRecorder()
	handler.ServeHTTP(rrVids, reqVids)
	if rrVids.Code != http.StatusOK {
		t.Fatalf("GET /api/videos?camera_id=cam-push: expected 200, got %d", rrVids.Code)
	}
	var vids []database.Video
	_ = json.Unmarshal(rrVids.Body.Bytes(), &vids)
	if len(vids) != 1 || vids[0].CameraID != "cam-push" {
		t.Fatalf("expected 1 video for cam-push, got %+v", vids)
	}

	reqDates := httptest.NewRequest(http.MethodGet, "/api/videos/dates?camera_id=cam-push", nil)
	reqDates.AddCookie(cookie)
	rrDates := httptest.NewRecorder()
	handler.ServeHTTP(rrDates, reqDates)
	if rrDates.Code != http.StatusOK {
		t.Fatalf("GET /api/videos/dates?camera_id=cam-push: expected 200, got %d", rrDates.Code)
	}
	var dates []string
	_ = json.Unmarshal(rrDates.Body.Bytes(), &dates)
	if len(dates) != 1 || dates[0] != "2026-11-29" {
		t.Fatalf("expected ['2026-11-29'] for cam-push, got %v", dates)
	}

	// Unknown camera live -> 404; push_ingest live without stream -> 503
	reqUnknownLive := httptest.NewRequest(http.MethodGet, "/cameras/nope/live.mjpg", nil)
	reqUnknownLive.AddCookie(cookie)
	rrUnknownLive := httptest.NewRecorder()
	handler.ServeHTTP(rrUnknownLive, reqUnknownLive)
	if rrUnknownLive.Code != http.StatusNotFound {
		t.Fatalf("GET /cameras/nope/live.mjpg: expected 404, got %d", rrUnknownLive.Code)
	}

	reqPushLive := httptest.NewRequest(http.MethodGet, "/cameras/cam-push/live.mjpg", nil)
	reqPushLive.AddCookie(cookie)
	rrPushLive := httptest.NewRecorder()
	handler.ServeHTTP(rrPushLive, reqPushLive)
	if rrPushLive.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /cameras/cam-push/live.mjpg: expected 503, got %d", rrPushLive.Code)
	}
}
