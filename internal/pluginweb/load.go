package pluginweb

import (
	"sync"
	"time"
)

// A slow or terminated browser must never strand a blank editor. The timer
// owns only the page binding; reloading a page leaves the model intact.
type loadMonitor struct {
	mu                sync.Mutex
	timer             *time.Timer
	complete, stopped bool
	report            func()
}

func (m *loadMonitor) start(timeout time.Duration, report func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.report = report
	m.timer = time.AfterFunc(timeout, func() { m.stop(true, true) })
}

func (m *loadMonitor) loaded() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.stopped {
		m.complete = true
		m.timer.Stop()
	}
}

func (m *loadMonitor) ready() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.complete && !m.stopped
}

func (m *loadMonitor) fail()  { m.stop(false, true) }
func (m *loadMonitor) close() { m.stop(false, false) }
func (m *loadMonitor) stop(loadingOnly, report bool) {
	m.mu.Lock()
	if m.stopped || loadingOnly && m.complete {
		m.mu.Unlock()
		return
	}
	m.stopped = true
	m.timer.Stop()
	fn := m.report
	m.report = nil
	m.mu.Unlock()
	if report && fn != nil {
		fn()
	}
}
