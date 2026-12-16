package app

import (
	"errors"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDarwinStopRejectsStaleKernelPIDVersion(t *testing.T) {
	child := exec.Command("sleep", "2")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Wait()
	token, err := stopAuditToken(child.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	token[7] ^= 1 << 31
	if err := signalAuditToken(token); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("stale audit token should return ESRCH, got %v", err)
	}
}
