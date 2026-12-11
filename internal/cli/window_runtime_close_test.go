package cli

import (
	"testing"

	"gode/internal/engine"
	"gode/internal/ipc"
)

func TestClosingWindowReleasesPublicSocketBeforeServicesFinish(t *testing.T) {
	dir := t.TempDir()
	eng, err := engine.New(dir, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	server, err := ipc.Listen(dir, eng)
	if err != nil {
		t.Fatal(err)
	}
	rt := &windowRuntime{eng: eng, ipcSrv: server}
	old, closing := rt.beginClose()
	defer old.Close()
	if closing != eng {
		t.Fatal("lost engine to drain")
	}
	reopened, err := ipc.Listen(dir, eng)
	if err != nil {
		t.Fatalf("old listener blocks a reopened window: %v", err)
	}
	defer reopened.Close()
	_ = old.Close()
	client, err := ipc.Dial(dir)
	if err != nil {
		t.Fatalf("old cleanup removed the new listener: %v", err)
	}
	_ = client.Close()
}
