package voice

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const Supported = true

var busy atomic.Bool

var loadFrameworks = sync.OnceValue(func() error {
	for _, name := range []string{"Foundation", "AVFoundation", "AVFAudio", "Speech"} {
		_, err := purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return err
		}
	}
	return nil
})

func send(id objc.ID, name string, args ...any) objc.ID {
	return id.Send(objc.RegisterName(name), args...)
}

func class(name string) objc.ID    { return objc.ID(objc.GetClass(name)) }
func nsString(text string) objc.ID { return send(class("NSString"), "stringWithUTF8String:", text) }
func fileURL(path string) objc.ID  { return send(class("NSURL"), "fileURLWithPath:", nsString(path)) }

// Run is invoked only on a microphone click. The foreground application
// continues running its main loop to deliver the two permission callbacks.
func Run(ctx context.Context, stop <-chan struct{}, report func(Status)) (string, error) {
	if !busy.CompareAndSwap(false, true) {
		return "", ErrBusy
	}
	defer busy.Store(false)
	if err := loadFrameworks(); err != nil {
		return "", err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")

	// macOS terminates an unbundled process that requests a protected
	// resource without purpose strings. Report the issue before asking.
	bundle := send(class("NSBundle"), "mainBundle")
	for _, key := range []string{"NSMicrophoneUsageDescription", "NSSpeechRecognitionUsageDescription"} {
		if send(bundle, "objectForInfoDictionaryKey:", nsString(key)) == 0 {
			return "", ErrUnsupported
		}
	}
	if err := authorizeMicrophone(ctx); err != nil {
		return "", err
	}
	d := &macDevice{offline: findWhisper()}
	if d.offline == nil || time.Now().Unix() >= retrySpeechAfter.Load() {
		err := authorizeSpeech(ctx)
		if err == nil {
			r := send(class("SFSpeechRecognizer"), "new")
			if r != 0 {
				defer send(r, "release")
				if objc.Send[bool](r, objc.RegisterName("supportsOnDeviceRecognition")) && objc.Send[bool](r, objc.RegisterName("isAvailable")) {
					d.recognizer = r
				}
			}
		} else if d.offline == nil || ctx.Err() != nil {
			return "", err
		}
	}
	if d.recognizer == 0 && d.offline == nil {
		return "", ErrOffline
	}
	return capture(ctx, stop, report, d)
}

func authorizeMicrophone(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// AVAuthorizationStatus and SFSpeechRecognizerAuthorizationStatus both
	// use 0 for undetermined and 3 for authorized.
	const authorized = 3
	capture := class("AVCaptureDevice")
	audio := nsString("soun") // AVMediaTypeAudio
	switch send(capture, "authorizationStatusForMediaType:", audio) {
	case 0:
		ch := make(chan bool, 1)
		block := objc.NewBlock(func(_ objc.Block, allowed bool) { ch <- allowed })
		send(capture, "requestAccessForMediaType:completionHandler:", audio, block)
		block.Release()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ok := <-ch:
			if !ok {
				return ErrMicrophone
			}
		}
	case authorized:
	default:
		return ErrMicrophone
	}
	return ctx.Err()
}

func authorizeSpeech(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	const authorized = 3
	speech := class("SFSpeechRecognizer")
	switch send(speech, "authorizationStatus") {
	case 0:
		ch := make(chan bool, 1)
		block := objc.NewBlock(func(_ objc.Block, status int) { ch <- status == authorized })
		send(speech, "requestAuthorization:", block)
		block.Release()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ok := <-ch:
			if !ok {
				return ErrSpeech
			}
		}
	case authorized:
	default:
		return ErrSpeech
	}
	return ctx.Err()
}

type macDevice struct {
	recorder   objc.ID
	recognizer objc.ID
	offline    *whisper
}

func recordingFormat() objc.ID {
	const pcmInt16 = 3
	return send(send(class("AVAudioFormat"), "alloc"), "initWithCommonFormat:sampleRate:channels:interleaved:", uintptr(pcmInt16), float64(16000), uint32(1), true)
}

func (d *macDevice) start(path string) error {
	format := recordingFormat()
	if format == 0 {
		return ErrAudio
	}
	defer send(format, "release")
	d.recorder = send(send(class("AVAudioRecorder"), "alloc"), "initWithURL:format:error:", fileURL(path), format, objc.ID(0))
	if d.recorder == 0 {
		return ErrAudio
	}
	// The recorder also enforces a cap if the app is suspended.
	if !objc.Send[bool](d.recorder, objc.RegisterName("recordForDuration:"), float64(MaxSeconds+1)) {
		send(d.recorder, "release")
		return ErrAudio
	}
	return nil
}

func (d *macDevice) recording() bool {
	return objc.Send[bool](d.recorder, objc.RegisterName("isRecording"))
}

func (d *macDevice) stop() {
	send(d.recorder, "stop")
	send(d.recorder, "release")
	d.recorder = 0
}

func recognitionRequest(path string) objc.ID {
	req := send(send(class("SFSpeechURLRecognitionRequest"), "alloc"), "initWithURL:", fileURL(path))
	send(req, "setRequiresOnDeviceRecognition:", true)
	send(req, "setShouldReportPartialResults:", false)
	return req
}

// A disconnected local service can keep reporting the same failure. Cancel
// that task and allow the next recording to use Whisper without another storm.
var retrySpeechAfter atomic.Int64

func (d *macDevice) transcribe(ctx context.Context, path string) (string, error) {
	if d.recognizer == 0 {
		return d.offline.transcribe(ctx, path)
	}
	native := ctx
	if d.offline != nil {
		var cancel context.CancelFunc
		native, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	text, err := d.transcribeApple(native, path)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err == nil || d.offline == nil {
		return text, err
	}
	if errors.Is(err, ErrDictationDisabled) || errors.Is(err, ErrService) {
		retrySpeechAfter.Store(time.Now().Add(5 * time.Minute).Unix())
	}
	return d.offline.transcribe(ctx, path)
}

func speechError(domain string, code int) error {
	kind := ErrRecognition
	switch domain {
	case "kLSRErrorDomain":
		switch code {
		case 102, 300:
			kind = ErrOffline
		case 201:
			kind = ErrDictationDisabled
		}
	case "kAFAssistantErrorDomain":
		switch code {
		case 1101, 1107:
			kind = ErrService
		case 1110:
			kind = ErrNoSpeech
		case 1700:
			kind = ErrSpeech
		}
	}
	return fmt.Errorf("%w (%s %d)", kind, domain, code)
}

func (d *macDevice) transcribeApple(ctx context.Context, path string) (string, error) {
	req := recognitionRequest(path)
	if req == 0 {
		return "", ErrOffline
	}
	defer send(req, "release")
	type reply struct {
		text string
		err  error
	}
	result := make(chan reply, 1)
	var once sync.Once
	block := objc.NewBlock(func(_ objc.Block, res, err objc.ID) {
		final := res != 0 && objc.Send[bool](res, objc.RegisterName("isFinal"))
		if !final && err == 0 {
			return
		}
		once.Do(func() {
			var out reply
			if final {
				s := send(send(res, "bestTranscription"), "formattedString")
				if s != 0 {
					out.text = strings.TrimSpace(objc.Send[string](s, objc.RegisterName("UTF8String")))
				}
			}
			if out.text == "" {
				out.err = ErrNoSpeech
				if err != 0 {
					domain := objc.Send[string](send(err, "domain"), objc.RegisterName("UTF8String"))
					out.err = speechError(domain, int(send(err, "code")))
				}
			}
			result <- out
		})
	})
	defer block.Release()
	task := send(d.recognizer, "recognitionTaskWithRequest:resultHandler:", req, block)
	if task == 0 {
		return "", ErrOffline
	}
	select {
	case <-ctx.Done():
		send(task, "cancel")
		return "", ctx.Err()
	case out := <-result:
		if out.err != nil {
			send(task, "cancel")
		}
		return out.text, out.err
	}
}
