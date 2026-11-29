package recorder

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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

func parseEpochSecondsNano(raw string) (time.Time, error) {
	parts := strings.SplitN(strings.TrimSpace(raw), ".", 2)
	if len(parts) != 2 {
		return time.Time{}, fmt.Errorf("invalid timestamp %q", raw)
	}
	sec, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	frac := parts[1]
	for len(frac) < 9 {
		frac += "0"
	}
	if len(frac) > 9 {
		frac = frac[:9]
	}
	nsec, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(sec, nsec), nil
}

func TestRecorderBackoffExponentialAndResetAfterStableSession(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "ffmpeg.pids")
	countFile := filepath.Join(tmpDir, "count")
	eventsFile := filepath.Join(tmpDir, "events")
	cleanupPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ >> %q
n=0
if [ -f %q ]; then
  n=$(cat %q)
fi
n=$((n + 1))
echo "$n" > %q
start_ts=$(date +%%s.%%N)
echo "start $n $start_ts" >> %q
if [ "$n" -eq 4 ]; then
  sleep 0.22
fi
end_ts=$(date +%%s.%%N)
echo "end $n $end_ts" >> %q
if [ "$n" -ge 5 ]; then
  sleep 1
fi
exit 1
`, pidFile, countFile, countFile, countFile, eventsFile, eventsFile)
	setupFakeFFmpeg(t, script)

	rec := New(testRTSPURL, filepath.Join(tmpDir, "videos"), 1, filepath.Join(tmpDir, "ffmpeg.log"))
	rec.initialBackoff = 60 * time.Millisecond
	rec.maxBackoff = 240 * time.Millisecond
	rec.stableDuration = 160 * time.Millisecond
	t.Cleanup(rec.Stop)

	rec.Start()

	deadline := time.Now().Add(5 * time.Second)
	reachedRun5 := false
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(eventsFile)
		if err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "start 5 ") && strings.Contains(line, ".") {
					reachedRun5 = true
					break
				}
			}
			if reachedRun5 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	rec.Stop()

	if !reachedRun5 {
		data, _ := os.ReadFile(eventsFile)
		t.Fatalf("timed out waiting for execution 5; events:\n%s", string(data))
	}

	data, err := os.ReadFile(eventsFile)
	if err != nil {
		t.Fatalf("failed to read events file: %v", err)
	}

	starts := make(map[int]time.Time)
	ends := make(map[int]time.Time)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		n, err1 := strconv.Atoi(fields[1])
		ts, err2 := parseEpochSecondsNano(fields[2])
		if err1 != nil || err2 != nil {
			continue
		}
		switch fields[0] {
		case "start":
			starts[n] = ts
		case "end":
			ends[n] = ts
		}
	}

	for i := 1; i <= 4; i++ {
		if _, ok := starts[i]; !ok {
			t.Fatalf("missing start timestamp for run %d", i)
		}
		if _, ok := ends[i]; !ok {
			t.Fatalf("missing end timestamp for run %d", i)
		}
	}
	if _, ok := starts[5]; !ok {
		t.Fatalf("missing start timestamp for run 5")
	}

	gap12 := starts[2].Sub(ends[1])
	gap23 := starts[3].Sub(ends[2])
	gap34 := starts[4].Sub(ends[3])
	gap45 := starts[5].Sub(ends[4])
	t.Logf("measured gaps: run1->2=%v, run2->3=%v, run3->4=%v, run4->5=%v", gap12, gap23, gap34, gap45)

	if gap34 < 200*time.Millisecond {
		t.Errorf("expected exponential backoff before run 4 (gap3->4 >= 200ms), got %v", gap34)
	}
	if gap45 >= 180*time.Millisecond {
		t.Errorf("expected backoff reset after stable run 4 (gap4->5 < 180ms), got %v", gap45)
	}
}
