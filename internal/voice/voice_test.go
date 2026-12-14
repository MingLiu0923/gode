package voice

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
)

type fakeDevice struct {
	path                string
	stopped, recognized bool
	err                 error
}

func (d *fakeDevice) start(path string) error {
	d.path = path
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		return err
	}
	return d.err
}
func (d *fakeDevice) stop()           { d.stopped = true }
func (d *fakeDevice) recording() bool { return !d.stopped }
func (d *fakeDevice) transcribe(ctx context.Context, path string) (string, error) {
	if !d.stopped || path != d.path {
		return "", errors.New("recording not finalized")
	}
	d.recognized = true
	return "  你好  ", nil
}

func TestRecordLifecycle(t *testing.T) {
	for _, tc := range []string{"stop", "cancel", "failure", "cancel-transcription"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stop := make(chan struct{})
			d := &fakeDevice{}
			if tc == "failure" {
				d.err = errors.New("device failed")
			}
			var phases []Phase
			s, err := capture(ctx, stop, func(p Status) {
				phases = append(phases, p.Phase)
				switch {
				case p.Phase == Recording && tc == "cancel":
					cancel()
				case p.Phase == Recording:
					close(stop)
				case p.Phase == Transcribing && tc == "cancel-transcription":
					cancel()
				}
			}, d)
			if tc == "stop" {
				if err != nil || s != "你好" || !d.recognized || !slices.Equal(phases, []Phase{Recording, Transcribing}) {
					t.Fatalf("capture %q, %v, %v", s, err, phases)
				}
			} else if s != "" || err == nil || d.recognized {
				t.Fatalf("failed/cancelled capture produced text %q: %v", s, err)
			}
			if tc != "failure" && !d.stopped {
				t.Fatal("recorder left active")
			}
			if _, err := os.Stat(d.path); !os.IsNotExist(err) {
				t.Fatal("temporary recording left on disk")
			}
		})
	}
}
