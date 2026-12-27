//go:build externalbin

package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/must"
)

const initAppHelperEnv = "IGLOO_TEST_INIT_APP_HELPER"

// The hardware device used to be blamed for an FFmpeg that answers -version and
// nothing else, and FFmpeg's own reason was dropped.
func TestInitAppLogsAnFFmpegThatCannotRunAndStarts(t *testing.T) {
	clearRuntimeConfigEnv(t)
	const reason = "libva.so.2: cannot open shared object file"
	working := fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{})
	broken := fakebin.Write(t, "ffmpeg", `
[ "$1" = "-version" ] && exit 0
echo '`+reason+`' >&2
exit 127
`)
	helper := exec.Command(os.Args[0], "-test.run=^TestInitAppHelperProcess$", "-test.count=1", "-test.v")
	helper.Dir = t.TempDir()
	helper.Env = append(os.Environ(), initAppHelperEnv+"=1",
		"IGLOO_FFMPEG_PATH="+broken, "IGLOO_FFPROBE_PATH="+working,
		"DB_PATH=igloo.db", "STATIC_DIR=static", "TRANSCODE_DIR=transcode",
		"DEFAULT_ADMIN_PASSWORD=password", "LOG_TO_STDOUT=true", "DEBUG=false",
	)
	output, err := helper.CombinedOutput()
	must.NoErr(t, err, "startup with a broken FFmpeg", string(output))

	want := `"level":"WARN","msg":"ffmpeg check failed at startup","check":"encoder list","error":"exit status 127: ` + reason + `"`
	loggedOnce := strings.Count(string(output), reason) == 1 && strings.Contains(string(output), want)
	if !loggedOnce {
		t.Fatalf("startup did not log FFmpeg's reason once as a warning:\n%s", output)
	}
}

func TestInitAppHelperProcess(t *testing.T) {
	if os.Getenv(initAppHelperEnv) == "" {
		t.Skip("helper process for TestInitAppLogsAnFFmpegThatCannotRunAndStarts")
	}
	app, err := InitApp()
	must.NoErr(t, err, "InitApp")
	app.ScanCancel()
	app.closeDatabase()
	app.closeLogger()
}
