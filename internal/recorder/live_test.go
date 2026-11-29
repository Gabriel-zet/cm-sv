package recorder

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testRTSPURL = "rtsp://user_test:pass_test@192.0.2.10:554/stream"

func setupFakeFFmpeg(t *testing.T, script string) string {
	t.Helper()
	binDir := t.TempDir()
	ffmpegPath := filepath.Join(binDir, "ffmpeg")
	if err := os.WriteFile(ffmpegPath, []byte(script), 0755); err != nil {
		t.Fatalf("failed to write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return binDir
}

func waitForPIDFile(t *testing.T, pidFile string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			s := strings.TrimSpace(string(data))
			if s != "" {
				lines := strings.Split(s, "\n")
				pid, err := strconv.Atoi(strings.TrimSpace(lines[len(lines)-1]))
				if err == nil && pid > 0 {
					return pid
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for PID file %s", pidFile)
	return 0
}

func cleanupPIDFile(t *testing.T, pidFile string) {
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

func TestLiveHLSStopIsIdempotentAndWaits(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "ffmpeg.pid")
	cleanupPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ > %q
trap 'sleep 0.15; exit 0' TERM
sleep 30
`, pidFile)
	setupFakeFFmpeg(t, script)

	live := NewLiveHLS(testRTSPURL, filepath.Join(tmpDir, "hls"), filepath.Join(tmpDir, "ffmpeg-live.log"))
	t.Cleanup(live.Stop)

	if err := live.Touch(); err != nil {
		t.Fatalf("Touch() failed: %v", err)
	}

	pid := waitForPIDFile(t, pidFile, 3*time.Second)

	live.Stop()

	if live.IsRunning() {
		t.Errorf("expected IsRunning() to be false immediately after Stop(), got true")
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Errorf("expected fake ffmpeg process (pid=%d) to be terminated and reaped after Stop() returned, but it still exists", pid)
	}

	// Second Stop() must be idempotent without panic or deadlock.
	live.Stop()
	if live.IsRunning() {
		t.Errorf("expected IsRunning() to remain false after second Stop()")
	}
}

func TestLiveHLSRestartDoesNotRaceWithOldWait(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "ffmpeg.pids")
	cleanupPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ >> %q
sleep 30
`, pidFile)
	setupFakeFFmpeg(t, script)

	live := NewLiveHLS(testRTSPURL, filepath.Join(tmpDir, "hls"), filepath.Join(tmpDir, "ffmpeg-live.log"))
	t.Cleanup(live.Stop)

	if err := live.Touch(); err != nil {
		t.Fatalf("first Touch() failed: %v", err)
	}
	_ = waitForPIDFile(t, pidFile, 3*time.Second)

	live.Stop()
	if err := live.Touch(); err != nil {
		t.Fatalf("second Touch() failed: %v", err)
	}

	time.Sleep(200 * time.Millisecond)

	if !live.IsRunning() {
		t.Fatalf("expected IsRunning() to remain true after restart, got false (old wait goroutine raced or second session never started)")
	}

	live.Stop()
}

func TestLiveHLSRedactsRTSPInLog(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "ffmpeg.pid")
	logPath := filepath.Join(tmpDir, "ffmpeg-live.log")
	cleanupPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ > %q
echo "Input #0, rtsp, from '%s':" >&2
echo "Opening '%s' for reading" >&2
sleep 30
`, pidFile, testRTSPURL, testRTSPURL)
	setupFakeFFmpeg(t, script)

	live := NewLiveHLS(testRTSPURL, filepath.Join(tmpDir, "hls"), logPath)
	t.Cleanup(live.Stop)

	if err := live.Touch(); err != nil {
		t.Fatalf("Touch() failed: %v", err)
	}
	_ = waitForPIDFile(t, pidFile, 3*time.Second)

	// Wait until fake ffmpeg actually wrote stderr output to the log file.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(logPath)
		if err == nil && len(data) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	live.Stop()

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("failed to read live log %s: %v", logPath, err)
	}
	content := string(data)
	if len(content) == 0 {
		t.Fatalf("expected non-empty log output in %s", logPath)
	}
	if strings.Contains(content, "pass_test") || strings.Contains(content, "user_test:pass_test") {
		t.Fatalf("RTSP credentials leaked in %s:\n%s", logPath, content)
	}
}

func TestLiveHLSFFmpegArgsCompatibility(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "ffmpeg.pid")
	argsFile := filepath.Join(tmpDir, "ffmpeg.args")
	cleanupPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ > %q
printf '%%s\n' "$@" > %q
sleep 30
`, pidFile, argsFile)
	setupFakeFFmpeg(t, script)

	live := NewLiveHLS(testRTSPURL, filepath.Join(tmpDir, "hls"), filepath.Join(tmpDir, "ffmpeg-live.log"))
	t.Cleanup(live.Stop)

	if err := live.Touch(); err != nil {
		t.Fatalf("Touch() failed: %v", err)
	}
	_ = waitForPIDFile(t, pidFile, 3*time.Second)

	deadline := time.Now().Add(2 * time.Second)
	var rawArgs string
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(argsFile); err == nil && len(data) > 0 {
			rawArgs = string(data)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	live.Stop()

	for _, want := range []string{"yuv420p", "44100", "temp_file", "init.mp4"} {
		if !strings.Contains(rawArgs, want) {
			t.Errorf("expected ffmpeg HLS args to include %q, got:\n%s", want, rawArgs)
		}
	}
}
