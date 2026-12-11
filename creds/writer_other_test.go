//go:build !linux && !windows

package creds

import (
	"errors"
	"testing"
)

func TestTwoWritersOpenOffLinux(t *testing.T) {
	dir := storeDir(t)
	first := openStore(t, dir)
	second := openStore(t, dir)
	mustCreate(t, first, "k", 0, storeRecord(t, "token"))
	// Only the mark comparison sees the other writer, at the next read.
	if _, err := second.Keys(); !errors.Is(err, ErrWriterLost) {
		t.Errorf("the second writer's Keys after the first committed = %v, want ErrWriterLost", err)
	}
}
