// Package testutil provides helpers shared by gateway and protocol tests.
package testutil

import (
	"errors"
	"os"
	"runtime"
	"testing"
	"time"
)

// TempDir lets Windows finish pending file deletions before testing removes
// the parent directory. testing retries sharing violations but not DIR_NOT_EMPTY.
func TempDir(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Cleanup(func() {
			for delay := time.Millisecond; delay <= 128*time.Millisecond; delay *= 2 {
				if !errors.Is(os.RemoveAll(dir), os.ErrExist) {
					return
				}
				time.Sleep(delay)
			}
			// t.TempDir performs the final removal and reports persistent errors.
		})
	}
	return dir
}
