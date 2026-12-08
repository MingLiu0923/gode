package dap

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDAP is an in-memory DAP peer standing in for `dlv dap`, so Client behavior
// that depends on message ordering can be tested deterministically without Delve.
type fakeDAP struct {
	t       *testing.T
	conn    net.Conn
	writeMu sync.Mutex
	seq     int

	mu   sync.Mutex
	reqs []dapMessage
	got  chan dapMessage

	// handle is invoked on the reader goroutine for every request and must not
	// block; it replies via f.reply (possibly later, from another goroutine).
	handle func(f *fakeDAP, req dapMessage)
}

// noCloseConn ignores Close so responses can still reach the Client after it
// closed its side, mimicking dlv answering in-flight requests during teardown.
type noCloseConn struct{ net.Conn }

func (noCloseConn) Close() error { return nil }

// newFakeClient returns a Client connected to a fakeDAP. Unhandled requests get an
// empty success response. When keepOpen is true, Client.Close does not sever the
// connection (the test cleanup does).
func newFakeClient(t *testing.T, cfg LaunchConfig, keepOpen bool, onChange func(Snapshot), handle func(f *fakeDAP, req dapMessage)) (*Client, *fakeDAP) {
	t.Helper()
	clientSide, serverSide := net.Pipe()
	t.Cleanup(func() {
		_ = clientSide.Close()
		_ = serverSide.Close()
	})
	f := &fakeDAP{t: t, conn: serverSide, got: make(chan dapMessage, 256), handle: handle}
	if f.handle == nil {
		f.handle = func(f *fakeDAP, req dapMessage) { f.reply(req, true, nil) }
	}
	var conn net.Conn = clientSide
	if keepOpen {
		conn = noCloseConn{clientSide}
	}
	c := newClient(t.TempDir(), cfg, nil, conn, "", onChange)
	go c.readLoop()
	go f.serve()
	return c, f
}

func (f *fakeDAP) serve() {
	br := bufio.NewReader(f.conn)
	for {
		n := -1
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if v, ok := strings.CutPrefix(line, "Content-Length: "); ok {
				n, _ = strconv.Atoi(v)
			}
		}
		if n <= 0 {
			continue
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(br, buf); err != nil {
			return
		}
		var msg dapMessage
		if json.Unmarshal(buf, &msg) != nil {
			continue
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, msg)
		f.mu.Unlock()
		select {
		case f.got <- msg:
		default:
		}
		f.handle(f, msg)
	}
}

func (f *fakeDAP) write(msg dapMessage) {
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	f.seq++
	msg.Seq = f.seq
	body, _ := json.Marshal(msg)
	_, _ = fmt.Fprintf(f.conn, "Content-Length: %d\r\n\r\n%s", len(body), body)
}

func (f *fakeDAP) reply(req dapMessage, success bool, body any) {
	var raw json.RawMessage
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	f.write(dapMessage{Type: "response", Command: req.Command, RequestSeq: req.Seq, Success: success, Body: raw})
}

func (f *fakeDAP) event(name string, body any) {
	var raw json.RawMessage
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	f.write(dapMessage{Type: "event", Event: name, Body: raw})
}

// waitRequest blocks until the client sends a request with the given command.
func (f *fakeDAP) waitRequest(command string, timeout time.Duration) dapMessage {
	f.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case msg := <-f.got:
			if msg.Command == command {
				return msg
			}
		case <-deadline:
			f.t.Fatalf("timed out waiting for %q request", command)
			return dapMessage{}
		}
	}
}

// requests returns the requests received so far with the given command.
func (f *fakeDAP) requests(command string) []dapMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []dapMessage
	for _, m := range f.reqs {
		if m.Command == command {
			out = append(out, m)
		}
	}
	return out
}
