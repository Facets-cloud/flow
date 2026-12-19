package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Event-log storage (harnessevents.go records, harnessstatus.go replays).
//
//   - Private: the directory is 0700 and every log 0600 (existing ones are
//     chmodded on the next write or on the one-time scrub).
//   - Bounded: once a log passes harnessEventsMaxBytes it is compacted to
//     one snapshot event (the replayed state of everything but the tail)
//     plus the last harnessEventsKeepTail events, so a replay never reads
//     more than about that much. A reader that cannot compact reads only
//     the last harnessEventsMaxBytes.
//   - Serialized: appends, compactions and the scrub take one flock on
//     events/.lock, so a compaction's rewrite never loses a concurrent
//     append.
//   - Scrubbed: logs from before the redaction carried raw tool input
//     ("input"); the first open after an upgrade rewrites every log without
//     it (stamp events/.scrubbed-v1).

const evSnapshot = "snapshot"

var (
	harnessEventsMaxBytes int64 = 256 << 10
	harnessEventsKeepTail       = 200
)

const harnessScrubStamp = ".scrubbed-v1"

// eventSnapshot is the replay state a compaction folded away.
type eventSnapshot struct {
	InTurn         bool           `json:"in_turn,omitempty"`
	EverTurn       bool           `json:"ever_turn,omitempty"`
	Open           []snapOpenTool `json:"open,omitempty"`
	LastKind       string         `json:"last_kind,omitempty"`
	LastAt         string         `json:"last_at,omitempty"`
	TurnStartAt    string         `json:"turn_start_at,omitempty"`
	TurnOrigin     string         `json:"turn_origin,omitempty"`
	LastUserTurnAt string         `json:"last_user_turn_at,omitempty"`
	PID            int            `json:"pid,omitempty"`
	PIDAt          string         `json:"pid_at,omitempty"`
	Harness        string         `json:"harness,omitempty"`
	TurnError      string         `json:"turn_error,omitempty"`
	TurnErrorMsg   string         `json:"turn_error_msg,omitempty"`
}

type snapOpenTool struct {
	ID      string `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Summary string `json:"summary,omitempty"`
	At      string `json:"at"`
}

func fmtSnapTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func snapTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// snapshotOf turns a replay into the snapshot event that restores it.
func snapshotOf(r replay) harnessEvent {
	sn := &eventSnapshot{InTurn: r.inTurn, EverTurn: r.everTurn, LastKind: r.last.Kind,
		LastAt: fmtSnapTime(r.lastAt), TurnStartAt: fmtSnapTime(r.turnStartAt), TurnOrigin: r.turnOrigin,
		LastUserTurnAt: fmtSnapTime(r.lastUserTurnAt), PID: r.pid, PIDAt: fmtSnapTime(r.pidAt), Harness: r.harness,
		TurnError: r.turnErr, TurnErrorMsg: r.turnErrMsg}
	for _, o := range r.open {
		sn.Open = append(sn.Open, snapOpenTool{ID: o.id, Name: o.name, Summary: o.input, At: fmtSnapTime(o.at)})
	}
	return harnessEvent{TS: sn.LastAt, Kind: evSnapshot, Snap: sn}
}

// replayFromSnapshot restores the replay a snapshot event holds.
func replayFromSnapshot(sn *eventSnapshot) replay {
	r := replay{inTurn: sn.InTurn, everTurn: sn.EverTurn, last: harnessEvent{Kind: sn.LastKind, TS: sn.LastAt},
		lastAt: snapTime(sn.LastAt), turnStartAt: snapTime(sn.TurnStartAt), turnOrigin: sn.TurnOrigin,
		lastUserTurnAt: snapTime(sn.LastUserTurnAt), pid: sn.PID, pidAt: snapTime(sn.PIDAt), harness: sn.Harness,
		turnErr: sn.TurnError, turnErrMsg: sn.TurnErrorMsg}
	for _, o := range sn.Open {
		r.open = append(r.open, openTool{id: o.ID, name: o.Name, input: o.Summary, at: snapTime(o.At)})
	}
	return r
}

// lockHarnessEvents takes the events-dir flock (fails open: a filesystem
// error returns a no-op unlock — recording must never fail a hook).
func lockHarnessEvents(dir string) func() {
	return flockPath(filepath.Join(dir, ".lock"))
}

// flockPath takes an exclusive flock on path, creating it (0600) and its
// directory (0700). Fails open.
func flockPath(path string) func() {
	unlock, err := lockFile(path)
	if err != nil {
		return func() {}
	}
	return unlock
}

func lockFile(path string) (func(), error) {
	return lockFileWithMode(path, syscall.LOCK_EX)
}

func lockFileWithMode(path string, mode int) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), mode); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// ensureEventsDir creates the events dir 0700 (tightening an existing one).
func ensureEventsDir(dir string) bool {
	if os.MkdirAll(dir, 0o700) != nil {
		return false
	}
	_ = os.Chmod(dir, 0o700)
	return true
}

// appendHarnessEvent appends ev to the log at path, compacting it when it
// has grown past harnessEventsMaxBytes.
func appendHarnessEvent(path string, ev harnessEvent) {
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if !ensureEventsDir(dir) {
		return
	}
	scrubLegacyHarnessEvents(dir)
	unlock := lockHarnessEvents(dir)
	defer unlock()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_ = f.Chmod(0o600)
	_, _ = f.Write(append(b, '\n'))
	fi, err := f.Stat()
	f.Close()
	if err == nil && fi.Size() > harnessEventsMaxBytes {
		_ = compactHarnessEventsLocked(path)
	}
}

// parseHarnessEvents decodes an event log (lines that fail to decode or
// carry no kind are skipped).
func parseHarnessEvents(r io.Reader) []harnessEvent {
	var out []harnessEvent
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var ev harnessEvent
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Kind != "" {
			out = append(out, ev)
		}
	}
	return out
}

// compactHarnessEventsLocked rewrites the log at path as a snapshot of all
// but the last harnessEventsKeepTail events plus that tail. Re-encoding
// drops any legacy "input" key. Caller holds the events lock.
func compactHarnessEventsLocked(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	evs := parseHarnessEvents(f)
	f.Close()
	if n := len(evs) - harnessEventsKeepTail; n > 0 {
		head := replayHarnessEvents(evs[:n])
		evs = append([]harnessEvent{snapshotOf(head)}, evs[n:]...)
	}
	return rewriteHarnessEvents(path, evs)
}

// rewriteHarnessEvents atomically replaces the log at path with evs (0600).
func rewriteHarnessEvents(path string, evs []harnessEvent) error {
	var buf bytes.Buffer
	for _, ev := range evs {
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		buf.Write(append(b, '\n'))
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	return os.Rename(tmp, path)
}

// scrubLegacyHarnessEvents runs once per flow root: every log is chmodded
// 0600 and any log holding a raw tool "input" (written before redaction)
// is rewritten without it.
func scrubLegacyHarnessEvents(dir string) {
	stamp := filepath.Join(dir, harnessScrubStamp)
	if _, err := os.Stat(stamp); err == nil {
		return
	}
	if _, err := os.Stat(dir); err != nil {
		return // nothing recorded yet; the first append creates the dir
	}
	unlock := lockHarnessEvents(dir)
	defer unlock()
	if _, err := os.Stat(stamp); err == nil {
		return
	}
	_ = os.Chmod(dir, 0o700)
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	ok := true
	for _, p := range files {
		_ = os.Chmod(p, 0o600)
		b, err := os.ReadFile(p)
		if err != nil {
			ok = false
			continue
		}
		if bytes.Contains(b, []byte(`"input":`)) {
			if rewriteHarnessEvents(p, parseHarnessEvents(bytes.NewReader(b))) != nil {
				ok = false
			}
		}
	}
	if ok {
		_ = os.WriteFile(stamp, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600)
	}
}

// readHarnessEvents loads session sid's event log (nil when none). An
// oversize log is compacted first; if that fails only its last
// harnessEventsMaxBytes are read, so a replay stays bounded.
func readHarnessEvents(sid string) []harnessEvent {
	path := harnessEventsPath(sid)
	if path == "" {
		return nil
	}
	scrubLegacyHarnessEvents(filepath.Dir(path))
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if fi.Size() > harnessEventsMaxBytes {
		unlock := lockHarnessEvents(filepath.Dir(path))
		if fi, err = os.Stat(path); err == nil && fi.Size() > harnessEventsMaxBytes {
			_ = compactHarnessEventsLocked(path)
		}
		unlock()
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var r io.Reader = f
	if fi, err := f.Stat(); err == nil && fi.Size() > harnessEventsMaxBytes {
		if _, err := f.Seek(fi.Size()-harnessEventsMaxBytes, io.SeekStart); err == nil {
			br := bufio.NewReader(f)
			_, _ = br.ReadString('\n') // drop the partial first line
			r = br
		}
	}
	return parseHarnessEvents(r)
}
