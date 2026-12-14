package ai

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

// Two windows can share a history directory without sharing a Manager.
// An open history view must not prevent a turn's final snapshot replacing
// the incomplete one, or observe a partially written transcript.
func TestSessionStoreConcurrentReadersSeeFinalTurn(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	writer, reader := NewSessionStore(dir), NewSessionStore(dir)
	s := NewDraftSession(root, "fixture", BackendOpenAICompat, "", ModeAsk, ApprovalReadOnly)
	text := strings.Repeat("sample answer ", 2048)
	s.Messages = []Message{{Role: "user", Text: "question", Done: true}, {Role: "assistant", Text: text}}
	if err := writer.Save(s); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	ready := make(chan struct{}, 2)
	var wg sync.WaitGroup
	for _, list := range []bool{false, true} {
		wg.Go(func() {
			ready <- struct{}{}
			for {
				select {
				case <-done:
					return
				default:
				}
				if list {
					history := reader.List(root, "")
					if len(history) != 1 || history[0].ID != s.ID {
						t.Error("conversation disappeared during save")
						return
					}
					continue
				}
				snap, err := reader.Load(root, s.ID)
				if err != nil || len(snap.Messages) != 2 || snap.Messages[1].Text != text {
					t.Errorf("incomplete conversation during save: %v", err)
					return
				}
			}
		})
	}
	<-ready
	<-ready
	for i := 1; i <= 20; i++ {
		s.Title = fmt.Sprintf("revision %d", i)
		s.Messages[1].Done = i == 20
		if err := writer.Save(s); err != nil {
			t.Errorf("save revision %d: %v", i, err)
			break
		}
	}
	close(done)
	wg.Wait()
	got, err := reader.Load(root, s.ID)
	if err != nil || got.Title != "revision 20" || len(got.Messages) != 2 || !got.Messages[1].Done {
		t.Fatalf("final reply missing: %v", err)
	}
}
