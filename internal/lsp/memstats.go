package lsp

import "fmt"

// GoplsMemoryStats summarizes live gopls process memory usage on the host.
type GoplsMemoryStats struct {
	TotalRSSBytes int64
	ProcessCount  int
}

// FormatBytesShort formats a byte size concisely for status bar and settings display.
func FormatBytesShort(b int64) string {
	if b <= 0 {
		return ""
	}
	const (
		mib = 1024 * 1024
		gib = 1024 * mib
	)
	if b >= gib {
		return fmt.Sprintf("%.1f GB", float64(b)/float64(gib))
	}
	mb := (b + mib/2) / mib
	if mb < 1 {
		mb = 1
	}
	return fmt.Sprintf("%d MB", mb)
}
