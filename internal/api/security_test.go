package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"camera-server/internal/database"
)

func TestLoginRateLimitingReturns429(t *testing.T) {
	srv, _, _, _ := newTestIngestServer(t, true, 16)
	handler := srv.Routes()

	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(`{"username":"test_user","password":"wrong"}`))
		req.RemoteAddr = "192.0.2.10:50001"
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, rr.Code)
		}
	}

	// 11th attempt from same IP must hit 429
	reqBlocked := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(`{"username":"test_user","password":"test_pass"}`))
	reqBlocked.RemoteAddr = "192.0.2.10:50002"
	rrBlocked := httptest.NewRecorder()
	handler.ServeHTTP(rrBlocked, reqBlocked)
	if rrBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("11th attempt: expected 429 Too Many Requests, got %d", rrBlocked.Code)
	}
	if rrBlocked.Header().Get("Retry-After") == "" {
		t.Errorf("expected Retry-After header on 429 response")
	}

	// Different IP must still succeed
	reqOtherIP := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(`{"username":"test_user","password":"test_pass"}`))
	reqOtherIP.RemoteAddr = "192.0.2.11:50001"
	rrOtherIP := httptest.NewRecorder()
	handler.ServeHTTP(rrOtherIP, reqOtherIP)
	if rrOtherIP.Code != http.StatusOK {
		t.Fatalf("different IP valid login: expected 200, got %d", rrOtherIP.Code)
	}
}

func TestIngestAuthFailureRateLimitingReturns429(t *testing.T) {
	srv, _, _, token := newTestIngestServer(t, true, 16)
	handler := srv.Routes()

	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/heartbeat", bytes.NewBufferString(`{}`))
		req.RemoteAddr = "192.0.2.20:40001"
		req.Header.Set("Authorization", "Bearer wrong-token")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("ingest fail %d: expected 401, got %d", i+1, rr.Code)
		}
	}

	reqBlocked := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/heartbeat", bytes.NewBufferString(`{}`))
	reqBlocked.RemoteAddr = "192.0.2.20:40002"
	reqBlocked.Header.Set("Authorization", "Bearer "+token)
	rrBlocked := httptest.NewRecorder()
	handler.ServeHTTP(rrBlocked, reqBlocked)
	if rrBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("21st ingest after 20 failures: expected 429, got %d", rrBlocked.Code)
	}

	reqOtherIP := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/heartbeat", bytes.NewBufferString(`{}`))
	reqOtherIP.RemoteAddr = "192.0.2.21:40001"
	reqOtherIP.Header.Set("Authorization", "Bearer "+token)
	rrOtherIP := httptest.NewRecorder()
	handler.ServeHTTP(rrOtherIP, reqOtherIP)
	if rrOtherIP.Code != http.StatusOK {
		t.Fatalf("other IP valid ingest: expected 200, got %d", rrOtherIP.Code)
	}
}

func TestSecurityHeadersPresent(t *testing.T) {
	srv, _, cookie, _ := newTestIngestServer(t, true, 16)
	handler := srv.Routes()

	for _, tc := range []struct {
		path string
		auth bool
	}{
		{"/", false},
		{"/api/health", true},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if tc.auth {
			req.AddCookie(cookie)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)

		if got := rr.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: expected X-Content-Type-Options=nosniff, got %q", tc.path, got)
		}
		if got := rr.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s: expected X-Frame-Options=DENY, got %q", tc.path, got)
		}
		if got := rr.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s: expected Referrer-Policy=no-referrer, got %q", tc.path, got)
		}
		if got := rr.Header().Get("Permissions-Policy"); got == "" {
			t.Errorf("%s: expected non-empty Permissions-Policy", tc.path)
		}
		csp := rr.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Errorf("%s: expected CSP with frame-ancestors 'none', got %q", tc.path, csp)
		}
	}
}

func TestLoginRejectsOversizedBody(t *testing.T) {
	srv, _, _, _ := newTestIngestServer(t, true, 16)
	handler := srv.Routes()

	bigBody := `{"username":"admin","password":"` + strings.Repeat("a", 10*1024) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(bigBody))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest && rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized login body: expected 400 or 413, got %d", rr.Code)
	}
}

func TestStreamVideoEnforcesRecordingsDirContainment(t *testing.T) {
	srv, db, cookie, _ := newTestIngestServer(t, true, 16)
	handler := srv.Routes()

	outsideFile := filepath.Join(t.TempDir(), "outside-secret.mp4")
	if err := os.WriteFile(outsideFile, []byte("SECRET_DATA"), 0644); err != nil {
		t.Fatalf("WriteFile outside failed: %v", err)
	}

	_, err := db.InsertVideo(&database.Video{
		CameraID:  "camera-01",
		Filename:  "escape-test.mp4",
		Path:      outsideFile,
		CreatedAt: time.Now(),
		Duration:  10,
		Size:      11,
		Status:    "complete",
	})
	if err != nil {
		t.Fatalf("InsertVideo failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/stream/escape-test.mp4", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden && rr.Code != http.StatusNotFound {
		t.Fatalf("expected /stream/ to block file outside recordingsDir (403 or 404), got %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "SECRET_DATA") {
		t.Fatalf("/stream/ leaked file contents outside recordingsDir")
	}
}

func TestIngestHeartbeatValidatesTelemetryBounds(t *testing.T) {
	srv, _, _, token := newTestIngestServer(t, true, 16)
	handler := srv.Routes()

	for _, payload := range []string{
		`{"queue_depth":0,"battery_pct":150}`,
		`{"queue_depth":0,"battery_pct":-1}`,
		`{"queue_depth":-5}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/ingest/cam-push/heartbeat", bytes.NewBufferString(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("payload %s: expected 400 Bad Request, got %d", payload, rr.Code)
		}
	}
}
