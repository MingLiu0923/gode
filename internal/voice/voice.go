// Package voice records a single chat dictation and converts it to a draft.
package voice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Phase int

const (
	Preparing Phase = iota
	Recording
	Transcribing
)

const MaxSeconds = 60

type Status struct {
	Phase   Phase
	Seconds int
}

type Runner func(context.Context, <-chan struct{}, func(Status)) (string, error)

var (
	ErrMicrophone        = errors.New("microphone access denied")
	ErrSpeech            = errors.New("speech recognition access denied")
	ErrOffline           = errors.New("on-device speech recognition unavailable")
	ErrDictationDisabled = errors.New("system speech service disabled")
	ErrService           = errors.New("speech recognition service disconnected")
	ErrRecognition       = errors.New("speech recognition failed")
	ErrFallback          = errors.New("local whisper transcription failed")
	ErrAudio             = errors.New("microphone recording failed")
	ErrNoSpeech          = errors.New("no speech recognized")
	ErrUnsupported       = errors.New("voice input requires the packaged macOS app")
	ErrBusy              = errors.New("another recording is in progress")
)

type device interface {
	start(path string) error
	recording() bool
	stop()
	transcribe(ctx context.Context, path string) (string, error)
}

func capture(ctx context.Context, stop <-chan struct{}, report func(Status), d device) (string, error) {
	dir, err := os.MkdirTemp("", "gode-voice-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "input.wav")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := d.start(path); err != nil {
		return "", err
	}
	err = listen(ctx, stop, report, d)
	d.stop()
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	report(Status{Phase: Transcribing})
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	text, err := d.transcribe(ctx, path)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", err
	}
	if text = strings.TrimSpace(text); text == "" {
		return "", ErrNoSpeech
	}
	return text, nil
}

func listen(ctx context.Context, stop <-chan struct{}, report func(Status), d device) error {
	started := time.Now()
	report(Status{Phase: Recording})
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stop:
			return nil
		case now := <-tick.C:
			seconds := int(now.Sub(started) / time.Second)
			if seconds >= MaxSeconds {
				return nil
			}
			if !d.recording() {
				return ErrAudio
			}
			report(Status{Phase: Recording, Seconds: seconds})
		}
	}
}
