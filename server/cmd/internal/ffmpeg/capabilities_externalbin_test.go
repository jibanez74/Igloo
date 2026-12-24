//go:build linux && externalbin

package ffmpeg

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/must"
)

const probeHelperEnv = "IGLOO_TEST_PROBE_HELPER"

// A probe of a file on a stalled disk used to outlive a server that crashed or
// was killed during it. The helper below plays the server.
func TestProbesStopWhenTheServerIsKilled(t *testing.T) {
	for _, tt := range []struct{ name, answers string }{
		{name: "version", answers: "none"},
		{name: "capability", answers: "-version"},
		{name: "metadata", answers: "-version"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pidPath := filepath.Join(t.TempDir(), "probe.pid")
			script := fakebin.Write(t, "stalled probe", `
[ "$1" = "`+tt.answers+`" ] && exit 0
echo $$ > `+fakebin.Quote(pidPath+".tmp")+`
mv `+fakebin.Quote(pidPath+".tmp")+" "+fakebin.Quote(pidPath)+`
exec sleep 60
`)
			helper := exec.Command(os.Args[0], "-test.run=^TestProbeHelperProcess$", "-test.count=1")
			helper.Env = append(os.Environ(),
				probeHelperEnv+"="+tt.name, "IGLOO_FFMPEG_PATH="+script, "IGLOO_FFPROBE_PATH="+script)
			err := helper.Start()
			must.NoErr(t, err, "start helper")

			deadline := time.Now().Add(testProcessTimeout)
			raw, err := os.ReadFile(pidPath)
			for err != nil && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
				raw, err = os.ReadFile(pidPath)
			}
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			_, pgrp, statErr := processStat(pid)
			_ = helper.Process.Kill()
			_ = helper.Wait()
			must.NoErr(t, err, "read probe pid")
			must.NoErr(t, parseErr, "parse probe pid")
			must.NoErr(t, statErr, "read probe process stat")

			deadline = time.Now().Add(testProcessTimeout)
			for !processGone(pid) {
				if time.Now().After(deadline) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					t.Fatalf("probe pid %d outlived the server that started it", pid)
				}
				time.Sleep(10 * time.Millisecond)
			}

			// A Ctrl-C at startup must reach the probe with the server.
			must.Eq(t, "probe process group", pgrp, syscall.Getpgrp())
		})
	}
}

func TestProbeHelperProcess(t *testing.T) {
	probe := os.Getenv(probeHelperEnv)
	if probe == "" {
		t.Skip("helper process for TestProbesStopWhenTheServerIsKilled")
	}
	if probe != "metadata" {
		_, _ = New()
		return
	}
	prober, err := ffprobe.New()
	must.NoErr(t, err, "resolve ffprobe")
	_, _ = prober.GetMetadata(context.Background(), "/stalled/movie.mkv")
}
