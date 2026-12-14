package voice

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ebitengine/purego/objc"
)

func TestSpeechErrorsKeepTheirCause(t *testing.T) {
	for _, tc := range []struct {
		domain string
		code   int
		want   error
	}{
		{"kLSRErrorDomain", 201, ErrDictationDisabled},
		{"kAFAssistantErrorDomain", 1101, ErrService},
		{"kAFAssistantErrorDomain", 1110, ErrNoSpeech},
		{"kAFAssistantErrorDomain", 1700, ErrSpeech},
		{"unknown", 1101, ErrRecognition},
	} {
		if got := speechError(tc.domain, tc.code); !errors.Is(got, tc.want) {
			t.Errorf("got %v want %v", got, tc.want)
		}
	}
}

func TestWhisperRejectsSilentRecording(t *testing.T) {
	tmp := t.TempDir()
	wav := filepath.Join(tmp, "input.wav")
	buf := make([]byte, 44+32000)
	copy(buf, "RIFF")
	binary.LittleEndian.PutUint32(buf[4:], uint32(len(buf)-8))
	copy(buf[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(buf[16:], 16)
	copy(buf[36:], "data")
	binary.LittleEndian.PutUint32(buf[40:], 32000)
	if err := os.WriteFile(wav, buf, 0600); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(tmp, "mock whisper")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\necho 'test transcription'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	d := &macDevice{offline: &whisper{cli: cli, model: "model"}}
	if text, err := d.transcribe(context.Background(), wav); !errors.Is(err, ErrNoSpeech) || text != "" {
		t.Fatalf("silence produced %q, %v", text, err)
	}
	for i := 44; i < len(buf); i += 2 {
		binary.LittleEndian.PutUint16(buf[i:], 1024)
	}
	if err := os.WriteFile(wav, buf, 0600); err != nil {
		t.Fatal(err)
	}
	if text, err := d.transcribe(context.Background(), wav); err != nil || text != "test transcription" {
		t.Fatalf("got %q, %v", text, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.transcribe(ctx, wav); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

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
	if got := send(format, "commonFormat"); got != 3 || !objc.Send[bool](format, objc.RegisterName("isInterleaved")) {
		t.Fatalf("expected interleaved 16-bit PCM for both transcribers, got %v", got)
	}
	req := recognitionRequest(filepath.Join(t.TempDir(), "sample.wav"))
	if req == 0 {
		t.Fatal("no speech request")
	}
	defer send(req, "release")
	if !objc.Send[bool](req, objc.RegisterName("requiresOnDeviceRecognition")) ||
		objc.Send[bool](req, objc.RegisterName("shouldReportPartialResults")) {
		t.Fatal("expected a local, final-only transcription")
	}
}
