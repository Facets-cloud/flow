// Package ps reads the process table.
package ps

import (
	"os/exec"
	"sync"
)

// Scan runs ps: one "pid lstart command" row per process, no header.
// Overridable in tests.
var Scan = func() ([]byte, error) {
	return exec.Command("ps", "-axww", "-o", "pid=,lstart=,command=").Output()
}

var (
	mu   sync.Mutex
	held func() ([]byte, error)
)

// Table returns the process table. Every call scans afresh, so a caller
// polling for a process to appear or exit sees it, except under Hold.
func Table() ([]byte, error) {
	mu.Lock()
	table := held
	mu.Unlock()
	if table == nil {
		table = Scan
	}
	return table()
}

// Hold makes Table answer from one scan, taken on first use, until release
// is called. It is for read-only commands that want one consistent view.
func Hold() (release func()) {
	mu.Lock()
	defer mu.Unlock()
	held = sync.OnceValues(Scan)
	return func() {
		mu.Lock()
		defer mu.Unlock()
		held = nil
	}
}
