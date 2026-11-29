package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func readAllPIDs(pidFile string) []int {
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

func waitForPIDCount(t *testing.T, pidFile string, count int, timeout time.Duration) []int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		pids := readAllPIDs(pidFile)
		if len(pids) >= count {
			return pids
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d PIDs in %s (got %d)", count, pidFile, len(readAllPIDs(pidFile)))
	return nil
}

func readStreamChunk(t *testing.T, body io.Reader) {
	t.Helper()
	type res struct {
		err error
	}
	ch := make(chan res, 1)
	go func() {
		r := bufio.NewReader(body)
		for {
			line, err := r.ReadString('\n')
			if strings.Contains(line, "FAKEJPEG") {
				ch <- res{nil}
				return
			}
			if err != nil {
				ch <- res{err}
				return
			}
		}
	}()

	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("failed reading stream chunk: %v", r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for stream chunk")
	}
}

func TestHandleLiveMJPEGLimitsConcurrentClients(t *testing.T) {
	pidDir := t.TempDir()
	pidFile := filepath.Join(pidDir, "ffmpeg.pids")
	cleanupAPIPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ >> %q
while true; do
  printf -- "--ffmpeg\r\nContent-Type: image/jpeg\r\n\r\nFAKEJPEG\r\n"
  sleep 0.05
done
`, pidFile)
	setupFakeFFmpegForAPI(t, script)

	srv, cookie, _ := newTestLiveServer(t)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	openStream := func() (*http.Response, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/camera/live.mjpg", nil)
		if err != nil {
			cancel()
			t.Fatalf("NewRequest failed: %v", err)
		}
		req.AddCookie(cookie)
		resp, err := ts.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatalf("Do failed: %v", err)
		}
		return resp, cancel
	}

	resp1, cancel1 := openStream()
	t.Cleanup(func() {
		cancel1()
		resp1.Body.Close()
	})
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("client 1: expected 200 OK, got %d", resp1.StatusCode)
	}
	readStreamChunk(t, resp1.Body)

	resp2, cancel2 := openStream()
	t.Cleanup(func() {
		cancel2()
		resp2.Body.Close()
	})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("client 2: expected 200 OK, got %d", resp2.StatusCode)
	}
	readStreamChunk(t, resp2.Body)

	waitForPIDCount(t, pidFile, 1, 2*time.Second)
	if pids := readAllPIDs(pidFile); len(pids) != 1 {
		t.Fatalf("expected 1 shared ffmpeg process for 2 concurrent clients, got %d (%v)", len(pids), pids)
	}

	// 3rd concurrent client must be rejected with 503 without spawning another ffmpeg.
	ctx3, cancel3 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel3()
	req3, err := http.NewRequestWithContext(ctx3, http.MethodGet, ts.URL+"/camera/live.mjpg", nil)
	if err != nil {
		t.Fatalf("NewRequest 3 failed: %v", err)
	}
	req3.AddCookie(cookie)
	resp3, err := ts.Client().Do(req3)
	if err != nil {
		t.Fatalf("Do 3 failed: %v", err)
	}
	resp3.Body.Close()

	if resp3.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("client 3: expected 503 Service Unavailable when 2 clients active, got %d", resp3.StatusCode)
	}
	if pids := readAllPIDs(pidFile); len(pids) != 1 {
		t.Fatalf("expected still 1 shared ffmpeg process after rejected 3rd client, got %d (%v)", len(pids), pids)
	}

	// Close client 1 to free a slot, then verify a new client can connect.
	cancel1()
	resp1.Body.Close()
	time.Sleep(150 * time.Millisecond)

	resp4, cancel4 := openStream()
	t.Cleanup(func() {
		cancel4()
		resp4.Body.Close()
	})
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("client 4 after slot release: expected 200 OK, got %d", resp4.StatusCode)
	}
	readStreamChunk(t, resp4.Body)

	// Close remaining clients and ensure all fake ffmpeg processes terminate.
	cancel2()
	resp2.Body.Close()
	cancel4()
	resp4.Body.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		allDead := true
		for _, pid := range readAllPIDs(pidFile) {
			if syscall.Kill(pid, 0) == nil {
				allDead = false
				break
			}
		}
		if allDead {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("expected all fake ffmpeg processes to terminate after closing all clients (pids=%v)", readAllPIDs(pidFile))
}

func TestHandleLiveMJPEGStartFailureReturns500(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	srv, cookie, _ := newTestLiveServer(t)
	handler := srv.Routes()

	req := httptest.NewRequest(http.MethodGet, "/camera/live.mjpg", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 Internal Server Error when ffmpeg fails to start, got %d (body=%q)", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if strings.Contains(body, "pass_test") || strings.Contains(body, "user_test:pass_test") {
		t.Fatalf("response leaked RTSP credentials: %q", body)
	}
}

type failingWriteResponseWriter struct {
	header http.Header
	status int
}

func (f *failingWriteResponseWriter) Header() http.Header {
	if f.header == nil {
		f.header = make(http.Header)
	}
	return f.header
}

func (f *failingWriteResponseWriter) WriteHeader(code int) {
	f.status = code
}

func (f *failingWriteResponseWriter) Write(p []byte) (int, error) {
	return 0, errors.New("broken pipe")
}

func TestHandleLiveMJPEGKillsProcessOnWriteError(t *testing.T) {
	pidDir := t.TempDir()
	pidFile := filepath.Join(pidDir, "ffmpeg.pid")
	cleanupAPIPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
trap '' PIPE
echo $$ > %q
while true; do
  printf -- "--ffmpeg\r\nContent-Type: image/jpeg\r\n\r\nFAKEJPEG\r\n"
  sleep 0.05
done
`, pidFile)
	setupFakeFFmpegForAPI(t, script)

	srv, _, _ := newTestLiveServer(t)

	// Intentionally use an uncanceled request context so only write failure triggers termination.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	req := httptest.NewRequest(http.MethodGet, "/camera/live.mjpg", nil).WithContext(ctx)
	w := &failingWriteResponseWriter{}

	done := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		srv.handleLiveMJPEG(w, req)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatalf("handleLiveMJPEG did not return within 3s after Write error (hung waiting for ffmpeg)")
	}

	if elapsed := time.Since(start); elapsed >= 3*time.Second {
		t.Fatalf("handleLiveMJPEG took too long (%v)", elapsed)
	}

	pids := waitForPIDCount(t, pidFile, 1, time.Second)
	if err := syscall.Kill(pids[0], 0); err == nil {
		t.Fatalf("expected fake ffmpeg process (pid=%d) to be killed and reaped after Write error, but it is still alive", pids[0])
	}
}

func TestHandleLiveMJPEGStopsActiveHLS(t *testing.T) {
	pidDir := t.TempDir()
	hlsPIDFile := filepath.Join(pidDir, "hls.pid")
	mjpegPIDFile := filepath.Join(pidDir, "mjpeg.pid")
	cleanupAPIPIDFile(t, hlsPIDFile)
	cleanupAPIPIDFile(t, mjpegPIDFile)

	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
  *mpjpeg*)
    echo $$ >> %q
    while true; do
      printf -- "--ffmpeg\r\nContent-Type: image/jpeg\r\n\r\nFAKEJPEG\r\n"
      sleep 0.05
    done
    ;;
  *)
    echo $$ >> %q
    sleep 30
    ;;
esac
`, mjpegPIDFile, hlsPIDFile)
	setupFakeFFmpegForAPI(t, script)

	srv, cookie, _ := newTestLiveServer(t)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	if err := srv.live.Touch(); err != nil {
		t.Fatalf("Touch() failed: %v", err)
	}
	hlsPIDs := waitForPIDCount(t, hlsPIDFile, 1, 2*time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/camera/live.mjpg", nil)
	if err != nil {
		t.Fatalf("NewRequest failed: %v", err)
	}
	req.AddCookie(cookie)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		resp.Body.Close()
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for MJPEG, got %d", resp.StatusCode)
	}
	readStreamChunk(t, resp.Body)

	if srv.live.IsRunning() {
		t.Fatalf("expected HLS to be stopped when MJPEG starts")
	}
	if err := syscall.Kill(hlsPIDs[0], 0); err == nil {
		t.Fatalf("expected HLS ffmpeg (pid=%d) to be terminated before MJPEG", hlsPIDs[0])
	}
}

func TestHandleLivePlaylistStopsActiveMJPEG(t *testing.T) {
	pidDir := t.TempDir()
	mjpegPIDFile := filepath.Join(pidDir, "mjpeg.pid")
	hlsPIDFile := filepath.Join(pidDir, "hls.pid")
	cleanupAPIPIDFile(t, mjpegPIDFile)
	cleanupAPIPIDFile(t, hlsPIDFile)

	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
  *mpjpeg*)
    echo $$ >> %q
    while true; do
      printf -- "--ffmpeg\r\nContent-Type: image/jpeg\r\n\r\nFAKEJPEG\r\n"
      sleep 0.05
    done
    ;;
  *)
    echo $$ >> %q
    for last; do :; done
    hls_dir=$(dirname "$last")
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
    ;;
esac
`, mjpegPIDFile, hlsPIDFile)
	setupFakeFFmpegForAPI(t, script)

	srv, cookie, _ := newTestLiveServer(t)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	// Start an active MJPEG client first.
	mjpegCtx, mjpegCancel := context.WithCancel(context.Background())
	mjpegReq, err := http.NewRequestWithContext(mjpegCtx, http.MethodGet, ts.URL+"/camera/live.mjpg", nil)
	if err != nil {
		t.Fatalf("NewRequest MJPEG failed: %v", err)
	}
	mjpegReq.AddCookie(cookie)
	mjpegResp, err := ts.Client().Do(mjpegReq)
	if err != nil {
		t.Fatalf("Do MJPEG failed: %v", err)
	}
	t.Cleanup(func() {
		mjpegCancel()
		mjpegResp.Body.Close()
	})
	readStreamChunk(t, mjpegResp.Body)
	mjpegPIDs := waitForPIDCount(t, mjpegPIDFile, 1, 2*time.Second)

	// Now request HLS playlist while MJPEG is still open: server must stop MJPEG first.
	hlsReq, err := http.NewRequest(http.MethodGet, ts.URL+"/camera/live.m3u8", nil)
	if err != nil {
		t.Fatalf("NewRequest HLS failed: %v", err)
	}
	hlsReq.AddCookie(cookie)
	hlsResp, err := ts.Client().Do(hlsReq)
	if err != nil {
		t.Fatalf("Do HLS failed: %v", err)
	}
	defer hlsResp.Body.Close()
	if hlsResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for HLS after stopping MJPEG, got %d", hlsResp.StatusCode)
	}

	if err := syscall.Kill(mjpegPIDs[0], 0); err == nil {
		t.Fatalf("expected MJPEG ffmpeg (pid=%d) to be terminated when HLS started", mjpegPIDs[0])
	}
}
