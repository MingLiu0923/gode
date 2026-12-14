package voice

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Whisper can invent a word on digital silence. Inspect the PCM16 mono WAV
// we just recorded, skipping any auxiliary chunks written by AVAudioRecorder.
func audibleRecording(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return false, ErrAudio
	}
	for data = data[12:]; len(data) >= 8; {
		n := int(binary.LittleEndian.Uint32(data[4:8]))
		if n > len(data)-8 {
			return false, ErrAudio
		}
		if string(data[:4]) == "data" {
			// Require at least 60 ms of signal above the noise floor.
			active := 0
			for pcm := data[8 : 8+n]; len(pcm) >= 640; pcm = pcm[640:] {
				var energy int64
				for i := 0; i < 640; i += 2 {
					sample := int64(int16(binary.LittleEndian.Uint16(pcm[i:])))
					energy += sample * sample
				}
				if energy > 320*32*32 {
					active++
					if active == 3 {
						return true, nil
					}
				}
			}
			return false, nil
		}
		data = data[min(len(data), 8+n+(n%2)):]
	}
	return false, ErrAudio
}

type whisper struct {
	cli, model string
}

// Use only explicit installation locations. A workspace executable must
// never be able to intercept a recording through a relative PATH entry.
func findWhisper() *whisper {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	for _, cli := range []string{"/opt/homebrew/bin/whisper-cli", "/usr/local/bin/whisper-cli"} {
		if _, err := exec.LookPath(cli); err != nil {
			continue
		}
		for _, name := range []string{"ggml-small.bin", "ggml-base.bin"} {
			path := filepath.Join(home, ".config", "gode", "voice", name)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				return &whisper{cli: cli, model: path}
			}
		}
	}
	return nil
}

func (w *whisper) transcribe(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if w == nil {
		return "", ErrOffline
	}
	audible, err := audibleRecording(path)
	if err != nil {
		return "", err
	}
	if !audible {
		return "", ErrNoSpeech
	}
	cmd := exec.CommandContext(ctx, w.cli, "-m", w.model, "-l", "auto", "-nt", "-np", "-f", path)
	cmd.Dir = filepath.Dir(path)
	// Keep model diagnostics out of the draft and don't log audio or text.
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", errors.Join(ErrFallback, err)
	}
	text := strings.TrimSpace(string(out))
	if text == "" || text == "[BLANK_AUDIO]" || text == "[Silence]" {
		return "", ErrNoSpeech
	}
	return text, nil
}
