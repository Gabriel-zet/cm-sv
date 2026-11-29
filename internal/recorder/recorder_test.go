package recorder

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestRecorderStopIsIdempotentAndHandlesUnstarted(t *testing.T) {
	tmpDir := t.TempDir()

	// Calling Stop() on an unstarted Recorder must not panic.
	unstarted := New(testRTSPURL, filepath.Join(tmpDir, "unstarted"), 1, filepath.Join(tmpDir, "unstarted.log"))
	unstarted.Stop()

	pidFile := filepath.Join(tmpDir, "ffmpeg.pid")
	cleanupPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ > %q
sleep 30
`, pidFile)
	setupFakeFFmpeg(t, script)

	rec := New(testRTSPURL, filepath.Join(tmpDir, "videos"), 1, filepath.Join(tmpDir, "ffmpeg.log"))
	t.Cleanup(rec.Stop)

	rec.Start()
	pid := waitForPIDFile(t, pidFile, 3*time.Second)

	// Calling Stop() concurrently twice must not panic or deadlock.
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		wg.Add(2)
		for i := 0; i < 2; i++ {
			go func() {
				defer wg.Done()
				rec.Stop()
			}()
		}
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("concurrent Stop() calls deadlocked or timed out")
	}

	// Sequential Stop() after already stopped must also be safe.
	rec.Stop()

	if err := syscall.Kill(pid, 0); err == nil {
		t.Errorf("expected fake ffmpeg process (pid=%d) to be terminated after Stop()", pid)
	}
}

func TestRecorderRedactsRTSPInLogAndClosesCleanly(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "ffmpeg.pid")
	logPath := filepath.Join(tmpDir, "ffmpeg.log")
	cleanupPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ >> %q
i=0
while [ $i -lt 20 ]; do
  echo "Input #0, rtsp, from '%s': line=$i" >&2
  i=$((i + 1))
done
exit 1
`, pidFile, testRTSPURL)
	setupFakeFFmpeg(t, script)

	rec := New(testRTSPURL, filepath.Join(tmpDir, "videos"), 1, logPath)
	t.Cleanup(rec.Stop)

	rec.Start()

	// Wait until at least one iteration wrote to ffmpeg.log and finished/restarted.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(logPath)
		if err == nil && len(data) > 0 && rec.GetStatus().RestartCount >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	rec.Stop()

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("failed to read recorder log %s: %v", logPath, err)
	}
	content := string(data)
	if len(content) == 0 {
		t.Fatalf("expected non-empty log output in %s", logPath)
	}
	if strings.Contains(content, "pass_test") || strings.Contains(content, "user_test:pass_test") {
		t.Fatalf("RTSP credentials leaked in %s:\n%s", logPath, content)
	}
}
