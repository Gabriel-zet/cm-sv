package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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

func setupFakeFFprobeForAPI(t *testing.T, script string) {
	t.Helper()
	binDir := t.TempDir()
	ffprobePath := filepath.Join(binDir, "ffprobe")
	if err := os.WriteFile(ffprobePath, []byte(script), 0755); err != nil {
		t.Fatalf("failed to write fake ffprobe: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func newTestIngestServer(t *testing.T, pushEnabled bool, maxSegMB int) (*Server, *database.DB, *http.Cookie, string) {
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

	ingestToken, ingestHash, err := auth.GenerateIngestToken()
	if err != nil {
		t.Fatalf("GenerateIngestToken failed: %v", err)
	}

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
				ID:                  "cam-push",
				Name:                "Portao Push",
				Enabled:             boolPtrAPI(pushEnabled),
				Mode:                config.CameraModePushIngest,
				IngestTokenHash:     ingestHash,
				QuotaPct:            40,
				MaxSegmentMB:        maxSegMB,
				OfflineAfterSeconds: 90,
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

	passHash, err := auth.HashPassword("test_pass")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	authMgr := auth.NewManager("test_user", passHash)
	sessToken, err := authMgr.Login("test_user", "test_pass")
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	cookie := &http.Cookie{Name: "camera_session", Value: sessToken}

	srv := NewServerWithManager(cfg, db, st, camMgr, authMgr, t.TempDir())
	return srv, db, cookie, ingestToken
}

func TestIngestAuthMatrix(t *testing.T) {
	srv, _, _, token := newTestIngestServer(t, true, 16)
	handler := srv.Routes()

	// Missing token -> 401
	reqNoTok := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/heartbeat", bytes.NewBufferString(`{}`))
	rrNoTok := httptest.NewRecorder()
	handler.ServeHTTP(rrNoTok, reqNoTok)
	if rrNoTok.Code != http.StatusUnauthorized {
		t.Fatalf("missing token: expected 401, got %d", rrNoTok.Code)
	}

	// Wrong token -> 401
	reqWrong := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/heartbeat", bytes.NewBufferString(`{}`))
	reqWrong.Header.Set("Authorization", "Bearer invalid-token")
	rrWrong := httptest.NewRecorder()
	handler.ServeHTTP(rrWrong, reqWrong)
	if rrWrong.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: expected 401, got %d", rrWrong.Code)
	}

	// Token passed only in query string -> 401
	reqQuery := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/heartbeat?token="+token, bytes.NewBufferString(`{}`))
	rrQuery := httptest.NewRecorder()
	handler.ServeHTTP(rrQuery, reqQuery)
	if rrQuery.Code != http.StatusUnauthorized {
		t.Fatalf("query token: expected 401, got %d", rrQuery.Code)
	}

	// rtsp_pull camera -> 400
	reqRTSP := httptest.NewRequest(http.MethodPost, "/api/ingest/camera-01/heartbeat", bytes.NewBufferString(`{}`))
	reqRTSP.Header.Set("Authorization", "Bearer "+token)
	rrRTSP := httptest.NewRecorder()
	handler.ServeHTTP(rrRTSP, reqRTSP)
	if rrRTSP.Code != http.StatusBadRequest {
		t.Fatalf("rtsp_pull ingest: expected 400, got %d", rrRTSP.Code)
	}

	// Unknown camera -> 404
	reqUnknown := httptest.NewRequest(http.MethodPost, "/api/ingest/nope/heartbeat", bytes.NewBufferString(`{}`))
	reqUnknown.Header.Set("Authorization", "Bearer "+token)
	rrUnknown := httptest.NewRecorder()
	handler.ServeHTTP(rrUnknown, reqUnknown)
	if rrUnknown.Code != http.StatusNotFound {
		t.Fatalf("unknown camera ingest: expected 404, got %d", rrUnknown.Code)
	}

	// Disabled push_ingest camera -> 403
	srvDisabled, _, _, tokenDisabled := newTestIngestServer(t, false, 16)
	reqDisabled := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/heartbeat", bytes.NewBufferString(`{}`))
	reqDisabled.Header.Set("Authorization", "Bearer "+tokenDisabled)
	rrDisabled := httptest.NewRecorder()
	srvDisabled.Routes().ServeHTTP(rrDisabled, reqDisabled)
	if rrDisabled.Code != http.StatusForbidden {
		t.Fatalf("disabled push_ingest camera: expected 403, got %d", rrDisabled.Code)
	}
}

func TestIngestHeartbeatUpdatesOnlineAndTelemetry(t *testing.T) {
	srv, _, cookie, token := newTestIngestServer(t, true, 16)
	handler := srv.Routes()

	findCamPush := func() camera.CameraSummary {
		req := httptest.NewRequest(http.MethodGet, "/api/cameras", nil)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /api/cameras: expected 200, got %d", rr.Code)
		}
		if strings.Contains(rr.Body.String(), token) || strings.Contains(rr.Body.String(), "sha256$") {
			t.Fatalf("GET /api/cameras leaked ingest token or hash: %s", rr.Body.String())
		}
		var cams []camera.CameraSummary
		if err := json.Unmarshal(rr.Body.Bytes(), &cams); err != nil {
			t.Fatalf("unmarshal cameras failed: %v", err)
		}
		for _, c := range cams {
			if c.ID == "cam-push" {
				return c
			}
		}
		t.Fatalf("cam-push not found in /api/cameras")
		return camera.CameraSummary{}
	}

	before := findCamPush()
	if before.Online {
		t.Fatalf("expected cam-push to start offline before heartbeat")
	}

	hbReq := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/heartbeat", bytes.NewBufferString(`{"queue_depth":3,"battery_pct":82,"source_info":"termux-ffmpeg"}`))
	hbReq.Header.Set("Authorization", "Bearer "+token)
	hbRR := httptest.NewRecorder()
	handler.ServeHTTP(hbRR, hbReq)
	if hbRR.Code != http.StatusOK {
		t.Fatalf("POST heartbeat: expected 200, got %d (body=%q)", hbRR.Code, hbRR.Body.String())
	}

	var hbResp map[string]interface{}
	if err := json.Unmarshal(hbRR.Body.Bytes(), &hbResp); err != nil {
		t.Fatalf("invalid heartbeat response JSON: %v", err)
	}
	if _, ok := hbResp["segment_minutes"]; !ok {
		t.Errorf("expected segment_minutes in heartbeat response: %v", hbResp)
	}
	if _, ok := hbResp["live_viewers"]; !ok {
		t.Errorf("expected live_viewers in heartbeat response: %v", hbResp)
	}

	after := findCamPush()
	if !after.Online {
		t.Fatalf("expected cam-push to be online after heartbeat")
	}
	if after.Telemetry == nil || after.Telemetry.QueueDepth != 3 || after.Telemetry.BatteryPct == nil || *after.Telemetry.BatteryPct != 82 || after.Telemetry.SourceInfo != "termux-ffmpeg" {
		t.Fatalf("unexpected telemetry on cam-push: %+v", after.Telemetry)
	}
}

func TestIngestSegmentEndpointLifecycle(t *testing.T) {
	script := `#!/bin/sh
for last; do :; done
if grep -q "VALID_MOOV" "$last" 2>/dev/null; then
  printf '{"format":{"duration":"60.0"}}\n'
  exit 0
fi
exit 1
`
	setupFakeFFprobeForAPI(t, script)

	srv, _, cookie, token := newTestIngestServer(t, true, 1) // max_segment_mb = 1 MiB
	handler := srv.Routes()

	// Valid upload -> 201 Created
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/segment?filename=2026-12-08_15-10-00.mp4", bytes.NewReader([]byte("ftypisomVALID_MOOV")))
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("valid segment upload: expected 201, got %d (body=%q)", rr.Code, rr.Body.String())
	}

	// Video appears in /api/videos?camera_id=cam-push
	reqList := httptest.NewRequest(http.MethodGet, "/api/videos?camera_id=cam-push", nil)
	reqList.AddCookie(cookie)
	rrList := httptest.NewRecorder()
	handler.ServeHTTP(rrList, reqList)
	if rrList.Code != http.StatusOK {
		t.Fatalf("GET /api/videos?camera_id=cam-push: expected 200, got %d", rrList.Code)
	}
	var vids []database.Video
	_ = json.Unmarshal(rrList.Body.Bytes(), &vids)
	if len(vids) != 1 || vids[0].CameraID != "cam-push" {
		t.Fatalf("expected 1 ingested video for cam-push, got %+v", vids)
	}

	// Retry exact filename -> 200 OK with duplicate: true
	reqRetry := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/segment?filename=2026-12-08_15-10-00.mp4", bytes.NewReader([]byte("ftypisomVALID_MOOV")))
	reqRetry.Header.Set("Authorization", "Bearer "+token)
	rrRetry := httptest.NewRecorder()
	handler.ServeHTTP(rrRetry, reqRetry)
	if rrRetry.Code != http.StatusOK {
		t.Fatalf("retry segment upload: expected 200, got %d (body=%q)", rrRetry.Code, rrRetry.Body.String())
	}
	var retryResp map[string]interface{}
	_ = json.Unmarshal(rrRetry.Body.Bytes(), &retryResp)
	if dup, _ := retryResp["duplicate"].(bool); !dup {
		t.Fatalf("expected duplicate=true in retry response, got %v", retryResp)
	}

	// Invalid MP4 -> 400 Bad Request
	reqBad := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/segment?filename=2026-12-08_15-20-00.mp4", bytes.NewReader([]byte("BAD_MP4")))
	reqBad.Header.Set("Authorization", "Bearer "+token)
	rrBad := httptest.NewRecorder()
	handler.ServeHTTP(rrBad, reqBad)
	if rrBad.Code != http.StatusBadRequest {
		t.Fatalf("corrupt segment upload: expected 400, got %d (body=%q)", rrBad.Code, rrBad.Body.String())
	}

	// Oversized payload (> 1 MiB) -> 413
	oversized := make([]byte, 1024*1024+16)
	reqBig := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/segment?filename=2026-12-08_15-30-00.mp4", bytes.NewReader(oversized))
	reqBig.Header.Set("Authorization", "Bearer "+token)
	rrBig := httptest.NewRecorder()
	handler.ServeHTTP(rrBig, reqBig)
	if rrBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized segment upload: expected 413, got %d (body=%q)", rrBig.Code, rrBig.Body.String())
	}
}

func TestIngestLiveJPEGAndMultipartStream(t *testing.T) {
	srv, _, cookie, token := newTestIngestServer(t, true, 16)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	// Unsupported content-type -> 415
	reqUnsupported, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/ingest/cam-push/live", bytes.NewBufferString("hello"))
	reqUnsupported.Header.Set("Authorization", "Bearer "+token)
	reqUnsupported.Header.Set("Content-Type", "text/plain")
	respUnsup, err := ts.Client().Do(reqUnsupported)
	if err != nil {
		t.Fatalf("unsupported request failed: %v", err)
	}
	respUnsup.Body.Close()
	if respUnsup.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for text/plain, got %d", respUnsup.StatusCode)
	}

	// Single JPEG frame push -> 200 OK
	jpegPayload := append([]byte{0xFF, 0xD8}, []byte("FAKEJPEG")...)
	jpegPayload = append(jpegPayload, 0xFF, 0xD9)

	reqJPEG, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/ingest/cam-push/live", bytes.NewReader(jpegPayload))
	reqJPEG.Header.Set("Authorization", "Bearer "+token)
	reqJPEG.Header.Set("Content-Type", "image/jpeg")
	respJPEG, err := ts.Client().Do(reqJPEG)
	if err != nil {
		t.Fatalf("single JPEG push failed: %v", err)
	}
	respJPEG.Body.Close()
	if respJPEG.StatusCode != http.StatusOK {
		t.Fatalf("single JPEG push: expected 200, got %d", respJPEG.StatusCode)
	}

	// Viewer GET /cameras/cam-push/live.mjpg receives the pushed frame
	vCtx, vCancel := context.WithTimeout(context.Background(), 3*time.Second)
	reqView, _ := http.NewRequestWithContext(vCtx, http.MethodGet, ts.URL+"/cameras/cam-push/live.mjpg", nil)
	reqView.AddCookie(cookie)
	respView, err := ts.Client().Do(reqView)
	if err != nil {
		vCancel()
		t.Fatalf("viewer GET live.mjpg failed: %v", err)
	}
	if respView.StatusCode != http.StatusOK {
		vCancel()
		respView.Body.Close()
		t.Fatalf("viewer GET live.mjpg: expected 200, got %d", respView.StatusCode)
	}
	readStreamChunk(t, respView.Body)
	vCancel()
	respView.Body.Close()

	// Streaming multipart push -> streams to connected viewer and blocks 2nd concurrent publisher with 409
	pr, pw := io.Pipe()
	pubCtx, pubCancel := context.WithCancel(context.Background())
	defer pubCancel()

	pubReq, _ := http.NewRequestWithContext(pubCtx, http.MethodPost, ts.URL+"/api/ingest/cam-push/live", pr)
	pubReq.Header.Set("Authorization", "Bearer "+token)
	pubReq.Header.Set("Content-Type", "multipart/x-mixed-replace; boundary=ffmpeg")

	pubDone := make(chan int, 1)
	go func() {
		resp, err := ts.Client().Do(pubReq)
		if err != nil {
			pubDone <- 0
			return
		}
		resp.Body.Close()
		pubDone <- resp.StatusCode
	}()

	// Write first frame to confirm publisher is registered
	frameChunk := fmt.Sprintf("--ffmpeg\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n%s\r\n", len(jpegPayload), string(jpegPayload))
	if _, err := pw.Write([]byte(frameChunk)); err != nil {
		t.Fatalf("pipe write frame 1 failed: %v", err)
	}
	time.Sleep(80 * time.Millisecond)

	// 2nd concurrent multipart publisher must get 409 Conflict
	pr2, pw2 := io.Pipe()
	pub2Ctx, pub2Cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer pub2Cancel()
	pub2Req, _ := http.NewRequestWithContext(pub2Ctx, http.MethodPost, ts.URL+"/api/ingest/cam-push/live", pr2)
	pub2Req.Header.Set("Authorization", "Bearer "+token)
	pub2Req.Header.Set("Content-Type", "multipart/x-mixed-replace; boundary=ffmpeg")
	_ = pw2.Close()
	respPub2, err := ts.Client().Do(pub2Req)
	if err != nil {
		t.Fatalf("2nd publisher request failed: %v", err)
	}
	respPub2.Body.Close()
	if respPub2.StatusCode != http.StatusConflict {
		t.Fatalf("2nd concurrent publisher: expected 409 Conflict, got %d", respPub2.StatusCode)
	}

	// Open viewer while streaming multipart is active and write another frame
	v2Ctx, v2Cancel := context.WithTimeout(context.Background(), 3*time.Second)
	reqView2, _ := http.NewRequestWithContext(v2Ctx, http.MethodGet, ts.URL+"/cameras/cam-push/live.mjpg", nil)
	reqView2.AddCookie(cookie)
	respView2, err := ts.Client().Do(reqView2)
	if err != nil {
		v2Cancel()
		t.Fatalf("viewer 2 GET live.mjpg failed: %v", err)
	}
	if _, err := pw.Write([]byte(frameChunk)); err != nil {
		t.Fatalf("pipe write frame 2 failed: %v", err)
	}
	readStreamChunk(t, respView2.Body)
	v2Cancel()
	respView2.Body.Close()

	_ = pw.Close()
	pubCancel()
	if code := <-pubDone; code != 0 && code != http.StatusOK {
		t.Fatalf("multipart publisher exited with unexpected status %d", code)
	}
}
