package engine

import (
	"sync"
	"testing"
	"time"
)

func TestEngineDrainsServicesBeforeClosingResources(t *testing.T) {
	e, err := New(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	stopping, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	if !e.StartBackgroundService(func() func() { return func() { close(stopping); <-release } }) {
		t.Fatal("open engine rejected worker")
	}
	go func() { _ = e.Close(); close(done) }()
	<-stopping
	if e.StartBackgroundService(func() func() { t.Error("service started during shutdown"); return func() {} }) {
		t.Fatal("late service registered")
	}
	var callers sync.WaitGroup
	callers.Add(1)
	go func() { defer callers.Done(); e.DrainBackgroundServices() }()
	e.lspMu.RLock()
	closed := e.closed
	e.lspMu.RUnlock()
	if closed {
		t.Error("engine closed resources before the task could save its result")
	}
	select {
	case <-done:
		t.Error("close returned while a worker was still running")
	default:
	}
	close(release)
	<-done
	callers.Wait()
	e.StartWatcher(time.Second)
	if e.watchStop != nil {
		t.Fatal("workspace switch restarted the watcher after close")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
}
