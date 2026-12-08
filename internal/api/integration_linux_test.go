package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"camera-server/internal/camera"
	"camera-server/internal/database"
)

func requireRealFFmpegAndFFprobe(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux integration test only")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not found in PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not found in PATH")
	}
}

func TestLinuxE2EPushIngestSegmentPlaybackAndQuotaRetention(t *testing.T) {
	requireRealFFmpegAndFFprobe(t)

	srv, _, cookie, token := newTestIngestServer(t, true, 32)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	mp4Path := filepath.Join(t.TempDir(), "sample.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-y",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-movflags", "+faststart",
		mp4Path,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg failed generating sample MP4: %v\n%s", err, string(out))
	}
	mp4Bytes, err := os.ReadFile(mp4Path)
	if err != nil {
		t.Fatalf("ReadFile sample.mp4 failed: %v", err)
	}

	// 1. Heartbeat marks cam-push online with telemetry
	hbReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/ingest/cam-push/heartbeat", bytes.NewBufferString(`{"queue_depth":2,"battery_pct":90,"source_info":"linux-e2e"}`))
	hbReq.Header.Set("Authorization", "Bearer "+token)
	hbResp, err := ts.Client().Do(hbReq)
	if err != nil {
		t.Fatalf("heartbeat request failed: %v", err)
	}
	hbResp.Body.Close()
	if hbResp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat expected 200, got %d", hbResp.StatusCode)
	}

	camReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/cameras", nil)
	camReq.AddCookie(cookie)
	camResp, err := ts.Client().Do(camReq)
	if err != nil {
		t.Fatalf("GET /api/cameras failed: %v", err)
	}
	var cams []camera.CameraSummary
	_ = json.NewDecoder(camResp.Body).Decode(&cams)
	camResp.Body.Close()
	foundOnline := false
	for _, c := range cams {
		if c.ID == "cam-push" && c.Online && c.Telemetry != nil && c.Telemetry.QueueDepth == 2 {
			foundOnline = true
		}
	}
	if !foundOnline {
		t.Fatalf("expected cam-push online with telemetry in /api/cameras, got %+v", cams)
	}

	// 2. Upload real MP4 -> validated by real ffprobe -> 201 Created
	segURL := ts.URL + "/api/ingest/cam-push/segment?filename=2026-12-08_15-00-00.mp4"
	segReq, _ := http.NewRequest(http.MethodPost, segURL, bytes.NewReader(mp4Bytes))
	segReq.Header.Set("Authorization", "Bearer "+token)
	segResp, err := ts.Client().Do(segReq)
	if err != nil {
		t.Fatalf("segment upload failed: %v", err)
	}
	segBody, _ := io.ReadAll(segResp.Body)
	segResp.Body.Close()
	if segResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created for valid MP4, got %d (%s)", segResp.StatusCode, string(segBody))
	}

	// 3. Re-upload exact same MP4 -> 200 OK with duplicate: true
	retryReq, _ := http.NewRequest(http.MethodPost, segURL, bytes.NewReader(mp4Bytes))
	retryReq.Header.Set("Authorization", "Bearer "+token)
	retryResp, err := ts.Client().Do(retryReq)
	if err != nil {
		t.Fatalf("retry upload failed: %v", err)
	}
	var retryPayload struct {
		Duplicate bool `json:"duplicate"`
	}
	_ = json.NewDecoder(retryResp.Body).Decode(&retryPayload)
	retryResp.Body.Close()
	if retryResp.StatusCode != http.StatusOK || !retryPayload.Duplicate {
		t.Fatalf("expected 200 OK with duplicate=true, got %d (%+v)", retryResp.StatusCode, retryPayload)
	}

	// 4. Query /api/videos and /api/videos/dates for cam-push
	vidsReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/videos?camera_id=cam-push", nil)
	vidsReq.AddCookie(cookie)
	vidsResp, err := ts.Client().Do(vidsReq)
	if err != nil {
		t.Fatalf("GET /api/videos failed: %v", err)
	}
	var vids []database.Video
	_ = json.NewDecoder(vidsResp.Body).Decode(&vids)
	vidsResp.Body.Close()
	if len(vids) != 1 || vids[0].Duration < 1 {
		t.Fatalf("expected 1 video with duration >= 1s, got %+v", vids)
	}
	video := vids[0]

	datesReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/videos/dates?camera_id=cam-push", nil)
	datesReq.AddCookie(cookie)
	datesResp, err := ts.Client().Do(datesReq)
	if err != nil {
		t.Fatalf("GET /api/videos/dates failed: %v", err)
	}
	var dates []string
	_ = json.NewDecoder(datesResp.Body).Decode(&dates)
	datesResp.Body.Close()
	if len(dates) != 1 || dates[0] != "2026-12-08" {
		t.Fatalf("expected ['2026-12-08'], got %v", dates)
	}

	// 5. Range playback via /stream/{filename}
	streamReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/stream/"+video.Filename, nil)
	streamReq.AddCookie(cookie)
	streamReq.Header.Set("Range", "bytes=0-1023")
	streamResp, err := ts.Client().Do(streamReq)
	if err != nil {
		t.Fatalf("GET /stream range failed: %v", err)
	}
	rangeBytes, _ := io.ReadAll(streamResp.Body)
	streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusPartialContent || !bytes.Contains(rangeBytes, []byte("ftyp")) {
		t.Fatalf("expected 206 Partial Content with ftyp box, got %d (len=%d)", streamResp.StatusCode, len(rangeBytes))
	}

	// 6. Update camera settings and storage settings in SQLite via API
	camPutReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/cameras/cam-push/settings", bytes.NewBufferString(`{"name":"Portao Push","enabled":true,"quota_pct":40,"segment_minutes":5,"offline_after_seconds":90}`))
	camPutReq.AddCookie(cookie)
	camPutResp, err := ts.Client().Do(camPutReq)
	if err != nil {
		t.Fatalf("PUT camera settings failed: %v", err)
	}
	camPutResp.Body.Close()
	if camPutResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT camera settings expected 200, got %d", camPutResp.StatusCode)
	}

	stPutReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/storage/settings", bytes.NewBufferString(`{"max_usage":65,"target_low":50}`))
	stPutReq.AddCookie(cookie)
	stPutResp, err := ts.Client().Do(stPutReq)
	if err != nil {
		t.Fatalf("PUT storage settings failed: %v", err)
	}
	stPutResp.Body.Close()
	if stPutResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT storage settings expected 200, got %d", stPutResp.StatusCode)
	}

	// 7. Delete video and verify file removal + 404 on /stream/
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/videos/"+strconv.FormatInt(video.ID, 10), nil)
	delReq.AddCookie(cookie)
	delResp, err := ts.Client().Do(delReq)
	if err != nil {
		t.Fatalf("DELETE video failed: %v", err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE video expected 200, got %d", delResp.StatusCode)
	}
	if _, err := os.Stat(video.Path); !os.IsNotExist(err) {
		t.Fatalf("expected physical file %s to be deleted", video.Path)
	}

	afterDelReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/stream/"+video.Filename, nil)
	afterDelReq.AddCookie(cookie)
	afterDelResp, err := ts.Client().Do(afterDelReq)
	if err != nil {
		t.Fatalf("GET /stream after delete failed: %v", err)
	}
	afterDelResp.Body.Close()
	if afterDelResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on /stream after delete, got %d", afterDelResp.StatusCode)
	}
}

func TestLinuxE2EPushLiveJPEGFromRealFFmpeg(t *testing.T) {
	requireRealFFmpegAndFFprobe(t)

	srv, _, cookie, token := newTestIngestServer(t, true, 16)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-f", "lavfi", "-i", "testsrc=duration=1:size=160x120:rate=5",
		"-frames:v", "1",
		"-f", "image2", "-vcodec", "mjpeg",
		"pipe:1",
	)
	jpegBytes, err := cmd.Output()
	if err != nil {
		t.Fatalf("ffmpeg failed generating single JPEG: %v", err)
	}
	if len(jpegBytes) < 4 || jpegBytes[0] != 0xFF || jpegBytes[1] != 0xD8 {
		t.Fatalf("expected valid JPEG SOI header from ffmpeg, got len=%d", len(jpegBytes))
	}

	pushReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/ingest/cam-push/live", bytes.NewReader(jpegBytes))
	pushReq.Header.Set("Authorization", "Bearer "+token)
	pushReq.Header.Set("Content-Type", "image/jpeg")
	pushResp, err := ts.Client().Do(pushReq)
	if err != nil {
		t.Fatalf("POST live JPEG failed: %v", err)
	}
	pushResp.Body.Close()
	if pushResp.StatusCode != http.StatusOK {
		t.Fatalf("POST live JPEG expected 200, got %d", pushResp.StatusCode)
	}

	vCtx, vCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer vCancel()
	viewReq, _ := http.NewRequestWithContext(vCtx, http.MethodGet, ts.URL+"/cameras/cam-push/live.mjpg", nil)
	viewReq.AddCookie(cookie)
	viewResp, err := ts.Client().Do(viewReq)
	if err != nil {
		t.Fatalf("GET live.mjpg failed: %v", err)
	}
	defer viewResp.Body.Close()
	if viewResp.StatusCode != http.StatusOK {
		t.Fatalf("GET live.mjpg expected 200, got %d", viewResp.StatusCode)
	}

	mr := multipart.NewReader(viewResp.Body, "ffmpeg")
	part, err := mr.NextPart()
	if err != nil {
		t.Fatalf("NextPart failed: %v", err)
	}
	clStr := part.Header.Get("Content-Length")
	cl, err := strconv.Atoi(clStr)
	if err != nil || cl <= 0 {
		t.Fatalf("expected valid Content-Length header on multipart JPEG part, got %q (err=%v)", clStr, err)
	}
	gotBytes := make([]byte, cl)
	if _, err := io.ReadFull(part, gotBytes); err != nil {
		_ = part.Close()
		t.Fatalf("ReadFull part failed: %v", err)
	}
	_ = part.Close()
	if !bytes.Equal(gotBytes, jpegBytes) {
		t.Fatalf("viewer received JPEG mismatch: got %d bytes, want %d bytes", len(gotBytes), len(jpegBytes))
	}
}

func TestLinuxE2EMultipartPushStreamFromRealFFmpeg(t *testing.T) {
	requireRealFFmpegAndFFprobe(t)

	srv, _, cookie, token := newTestIngestServer(t, true, 16)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	ffCtx, ffCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer ffCancel()

	cmd := exec.CommandContext(ffCtx, "ffmpeg",
		"-re",
		"-f", "lavfi", "-i", "testsrc=duration=4:size=160x120:rate=5",
		"-f", "mpjpeg", "-boundary_tag", "ffmpeg",
		"pipe:1",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe failed: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("ffmpeg Start failed: %v", err)
	}
	defer func() {
		ffCancel()
		_ = cmd.Wait()
	}()

	pubDone := make(chan int, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ffCtx, http.MethodPost, ts.URL+"/api/ingest/cam-push/live", stdout)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "multipart/x-mixed-replace; boundary=ffmpeg")
		resp, err := ts.Client().Do(req)
		if err != nil {
			pubDone <- 0
			return
		}
		resp.Body.Close()
		pubDone <- resp.StatusCode
	}()

	// Wait briefly for the first frame to make PushLiveHub live, then connect viewer.
	var viewResp *http.Response
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		vReq, _ := http.NewRequestWithContext(ffCtx, http.MethodGet, ts.URL+"/cameras/cam-push/live.mjpg", nil)
		vReq.AddCookie(cookie)
		resp, err := ts.Client().Do(vReq)
		if err != nil {
			t.Fatalf("viewer GET live.mjpg failed: %v", err)
		}
		if resp.StatusCode == http.StatusOK {
			viewResp = resp
			break
		}
		resp.Body.Close()
		time.Sleep(50 * time.Millisecond)
	}
	if viewResp == nil {
		t.Fatalf("timed out waiting for multipart push live stream to become available")
	}
	defer viewResp.Body.Close()

	mr := multipart.NewReader(viewResp.Body, "ffmpeg")
	framesRead := 0
	for framesRead < 2 {
		part, err := mr.NextPart()
		if err != nil {
			t.Fatalf("NextPart failed after %d frames: %v", framesRead, err)
		}
		payload, readErr := io.ReadAll(part)
		_ = part.Close()
		if readErr != nil {
			t.Fatalf("ReadAll frame failed: %v", readErr)
		}
		if len(payload) < 4 || payload[0] != 0xFF || payload[1] != 0xD8 {
			t.Fatalf("expected valid JPEG frame from multipart stream, got len=%d", len(payload))
		}
		framesRead++
	}

	ffCancel()
	_ = viewResp.Body.Close()
	<-pubDone
}
