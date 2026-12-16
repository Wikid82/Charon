package testutil

import (
	"bytes"
	"sync"
)

// SyncBuffer is a goroutine-safe io.Writer and string sink. Use it as the
// logger output in tests where background goroutines may log while the test
// reads the captured output; a bare bytes.Buffer races in that case.
type SyncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends p to the buffer under the lock.
func (b *SyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns the buffered output captured so far.
func (b *SyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
