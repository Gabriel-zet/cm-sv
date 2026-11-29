package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"camera-server/internal/auth"
	"camera-server/internal/config"
	"camera-server/internal/recorder"
)

const testCameraRTSP = "rtsp://user_test:pass_test@192.0.2.10:554/stream"

func setupFakeFFmpegForAPI(t *testing.T, script string) {
	t.Helper()
	binDir := t.TempDir()
	ffmpegPath := filepath.Join(binDir, "ffmpeg")
	if err := os.WriteFile(ffmpegPath, []byte(script), 0755); err != nil {
		t.Fatalf("failed to write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func cleanupAPIPIDFile(t *testing.T, pidFile string) {
	t.Helper()
	t.Cleanup(func() {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if pid, err := strconv.Atoi(line); err == nil && pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
}

func newTestLiveServer(t *testing.T) (*Server, *http.Cookie, string) {
	t.Helper()
	storageDir := t.TempDir()
	hlsDir := filepath.Join(storageDir, "hls")
	logPath := filepath.Join(storageDir, "ffmpeg-live.log")

	cfg := &config.Config{
		Storage: config.StorageConfig{Path: storageDir},
		Camera:  config.CameraConfig{RTSP: testCameraRTSP},
	}

	live := recorder.NewLiveHLS(cfg.Camera.RTSP, hlsDir, logPath)
	t.Cleanup(live.Stop)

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

	srv := NewServer(cfg, nil, nil, nil, live, authMgr, t.TempDir())
	return srv, cookie, hlsDir
}

func TestHandleLivePlaylistWaitsForValidPlaylistAndInit(t *testing.T) {
	pidDir := t.TempDir()
	pidFile := filepath.Join(pidDir, "ffmpeg.pid")
	cleanupAPIPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ > %q
for last; do :; done
hls_dir=$(dirname "$last")
: > "$hls_dir/live.m3u8"
sleep 0.6
printf 'ftyp' > "$hls_dir/init.mp4"
printf 'moof' > "$hls_dir/seg_000.m4s"
cat << 'EOF' > "$hls_dir/live.m3u8"
#EXTM3U
#EXT-X-VERSION:7
#EXT-X-TARGETDURATION:2
#EXT-X-MEDIA-SEQUENCE:0
#EXT-X-MAP:URI="init.mp4"
#EXTINF:2.000000,
seg_000.m4s
EOF
sleep 30
`, pidFile)
	setupFakeFFmpegForAPI(t, script)

	srv, cookie, _ := newTestLiveServer(t)
	handler := srv.Routes()

	req := httptest.NewRequest(http.MethodGet, "/camera/live.m3u8", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d (body=%q)", rr.Code, rr.Body.String())
	}
	ct := rr.Header().Get("Content-Type")
	if !strings.Contains(ct, "application/vnd.apple.mpegurl") {
		t.Errorf("expected Content-Type to contain application/vnd.apple.mpegurl, got %q", ct)
	}
	cc := rr.Header().Get("Cache-Control")
	if !strings.Contains(cc, "no-cache") {
		t.Errorf("expected Cache-Control to contain no-cache, got %q", cc)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "#EXTM3U") || !strings.Contains(body, "seg_000.m4s") {
		t.Errorf("expected non-empty valid playlist containing #EXTM3U and seg_000.m4s, got %q", body)
	}
}

func TestHandleLivePlaylistRespectsClientCancel(t *testing.T) {
	pidDir := t.TempDir()
	pidFile := filepath.Join(pidDir, "ffmpeg.pid")
	cleanupAPIPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ > %q
sleep 30
`, pidFile)
	setupFakeFFmpegForAPI(t, script)

	srv, cookie, _ := newTestLiveServer(t)
	handler := srv.Routes()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	req := httptest.NewRequest(http.MethodGet, "/camera/live.m3u8", nil).WithContext(ctx)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()

	start := time.Now()
	handler.ServeHTTP(rr, req)
	elapsed := time.Since(start)

	if elapsed >= time.Second {
		t.Fatalf("expected handler to abort promptly on client cancel (<1s), took %v (status=%d)", elapsed, rr.Code)
	}
}

func TestHandleLivePlaylistFailsFastWhenFFmpegExits(t *testing.T) {
	script := `#!/bin/sh
exit 1
`
	setupFakeFFmpegForAPI(t, script)

	srv, cookie, _ := newTestLiveServer(t)
	handler := srv.Routes()

	req := httptest.NewRequest(http.MethodGet, "/camera/live.m3u8", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()

	start := time.Now()
	handler.ServeHTTP(rr, req)
	elapsed := time.Since(start)

	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when ffmpeg exits immediately, got %d (body=%q)", rr.Code, rr.Body.String())
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("expected handler to fail fast (<2s) when ffmpeg dies, took %v", elapsed)
	}
}

func TestHandleLiveSegmentValidationAndHeaders(t *testing.T) {
	pidDir := t.TempDir()
	pidFile := filepath.Join(pidDir, "ffmpeg.pid")
	cleanupAPIPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ > %q
for last; do :; done
hls_dir=$(dirname "$last")
printf 'ftyp' > "$hls_dir/init.mp4"
printf 'moof' > "$hls_dir/seg_000.m4s"
sleep 30
`, pidFile)
	setupFakeFFmpegForAPI(t, script)

	srv, cookie, hlsDir := newTestLiveServer(t)
	handler := srv.Routes()

	// Start LiveHLS once so startLocked() does not wipe files mid-request.
	if err := srv.live.Touch(); err != nil {
		t.Fatalf("Touch() failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, errInit := os.Stat(filepath.Join(hlsDir, "init.mp4"))
		_, errSeg := os.Stat(filepath.Join(hlsDir, "seg_000.m4s"))
		if errInit == nil && errSeg == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	validCases := []string{"init.mp4", "seg_000.m4s"}
	for _, seg := range validCases {
		t.Run("valid_"+seg, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/camera/"+seg, nil)
			req.AddCookie(cookie)
			rr := httptest.NewRecorder()

			handler.ServeHTTP(rr, req)

			if rr.Code != http.StatusOK {
				t.Fatalf("GET /camera/%s: expected 200, got %d (body=%q)", seg, rr.Code, rr.Body.String())
			}
			ct := rr.Header().Get("Content-Type")
			if ct != "video/mp4" && ct != "video/iso.segment" {
				t.Errorf("GET /camera/%s: expected Content-Type video/mp4 or video/iso.segment, got %q", seg, ct)
			}
			if cc := rr.Header().Get("Cache-Control"); cc == "" {
				t.Errorf("GET /camera/%s: expected Cache-Control header to be present, got empty", seg)
			}
		})
	}

	t.Run("missing_segment_404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/camera/missing.m4s", nil)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()

		handler.ServeHTTP(rr, req)

		if rr.Code != http.StatusNotFound {
			t.Errorf("GET /camera/missing.m4s: expected 404, got %d", rr.Code)
		}
	})

	invalidSegments := []string{"../secret.mp4", "sub%2Finit.mp4", "evil.txt"}
	for _, seg := range invalidSegments {
		t.Run("invalid_"+seg, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/camera/placeholder", nil)
			req.SetPathValue("segment", seg)
			rr := httptest.NewRecorder()

			srv.handleLiveSegment(rr, req)

			if rr.Code != http.StatusBadRequest {
				t.Errorf("handleLiveSegment(%q): expected 400, got %d", seg, rr.Code)
			}
		})
	}
}

func TestHandleHealthRequiresAuthAndReportsMetrics(t *testing.T) {
	srv, cookie, _ := newTestLiveServer(t)
	handler := srv.Routes()

	// Unauthenticated request must return 401.
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rrUnauth := httptest.NewRecorder()
	handler.ServeHTTP(rrUnauth, reqUnauth)
	if rrUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/health without cookie: expected 401, got %d", rrUnauth.Code)
	}

	// Authenticated request must return 200 with safe health JSON.
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/health with cookie: expected 200, got %d (body=%q)", rr.Code, rr.Body.String())
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON from /api/health: %v", err)
	}
	if payload["status"] != "ok" {
		t.Errorf("expected status=ok, got %v", payload["status"])
	}
	for _, key := range []string{"recording_running", "live_hls_running", "live_mjpeg_clients", "uptime_seconds"} {
		if _, ok := payload[key]; !ok {
			t.Errorf("expected key %q in /api/health response, got %v", key, payload)
		}
	}
	if strings.Contains(rr.Body.String(), "pass_test") {
		t.Fatalf("/api/health leaked credentials: %q", rr.Body.String())
	}
}

func TestHandleListVideosValidatesDateParameter(t *testing.T) {
	srv, cookie, _ := newTestLiveServer(t)
	handler := srv.Routes()

	req := httptest.NewRequest(http.MethodGet, "/api/videos?date=invalid-date", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("GET /api/videos?date=invalid-date: expected 400, got %d (body=%q)", rr.Code, rr.Body.String())
	}
}

func TestPWAManifestAndServiceWorkerHeaders(t *testing.T) {
	srv, _, _ := newTestLiveServer(t)
	if err := os.WriteFile(filepath.Join(srv.frontend, "manifest.webmanifest"), []byte(`{"name":"DVR"}`), 0644); err != nil {
		t.Fatalf("WriteFile manifest failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srv.frontend, "sw.js"), []byte(`self.addEventListener("install", () => {});`), 0644); err != nil {
		t.Fatalf("WriteFile sw.js failed: %v", err)
	}

	handler := srv.Routes()

	reqManifest := httptest.NewRequest(http.MethodGet, "/manifest.webmanifest", nil)
	rrManifest := httptest.NewRecorder()
	handler.ServeHTTP(rrManifest, reqManifest)
	if rrManifest.Code != http.StatusOK {
		t.Fatalf("GET /manifest.webmanifest: expected 200, got %d", rrManifest.Code)
	}
	if ct := rrManifest.Header().Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
		t.Errorf("GET /manifest.webmanifest: expected application/manifest+json, got %q", ct)
	}

	reqSW := httptest.NewRequest(http.MethodGet, "/sw.js", nil)
	rrSW := httptest.NewRecorder()
	handler.ServeHTTP(rrSW, reqSW)
	if rrSW.Code != http.StatusOK {
		t.Fatalf("GET /sw.js: expected 200, got %d", rrSW.Code)
	}
	if cc := rrSW.Header().Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Errorf("GET /sw.js: expected Cache-Control no-cache, got %q", cc)
	}
}
