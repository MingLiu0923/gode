package voice

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ebitengine/purego/objc"
)

// Exercise the native bridge without requesting permission or recording.
func TestNativeAudioFormatAndPrivateRequest(t *testing.T) {
	if err := loadFrameworks(); err != nil {
		t.Fatal(err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")
	format := recordingFormat()
	if format == 0 {
		t.Fatal("no format")
	}
	defer send(format, "release")
	if got := objc.Send[float64](format, objc.RegisterName("sampleRate")); got != 16000 {
		t.Fatalf("sample rate %v", got)
	}
	if send(format, "channelCount") != 1 {
		t.Fatal("expected mono audio")
	}
	req := recognitionRequest(filepath.Join(t.TempDir(), "sample.caf"))
	if req == 0 {
		t.Fatal("no speech request")
	}
	defer send(req, "release")
	if !objc.Send[bool](req, objc.RegisterName("requiresOnDeviceRecognition")) ||
		objc.Send[bool](req, objc.RegisterName("shouldReportPartialResults")) {
		t.Fatal("expected a local, final-only transcription")
	}
}
