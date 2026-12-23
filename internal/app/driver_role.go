package app

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"flow/internal/flowdb"
)

// driverTag is the reserved tag that makes a task a DRIVER: it owns its
// outcome end to end and hands self-contained work to `flow auto`
// children. Regular bound tasks keep the lighter delegation block.
const driverTag = "driver"

// isDriverTask reports whether slug carries the reserved driver tag.
func isDriverTask(db *sql.DB, slug string) bool {
	tags, err := flowdb.GetTaskTags(db, slug)
	if err != nil {
		return false
	}
	for _, t := range tags {
		if t == driverTag {
			return true
		}
	}
	return false
}

// isDriverSlug is isDriverTask for callers without an open DB (hooks).
func isDriverSlug(slug string) bool {
	path, err := flowDBPath()
	if err != nil {
		return false
	}
	db, err := flowdb.OpenDB(path)
	if err != nil {
		return false
	}
	defer db.Close()
	return isDriverTask(db, slug)
}

// isDriverSession reports whether the task has an explicit driver brief or
// owns child tasks. The reserved driver tag remains a supported signal for
// tasks created before driver roles moved into briefs.
func isDriverSession(t *flowdb.Task) bool {
	if t == nil {
		return false
	}
	path, err := flowDBPath()
	if err != nil {
		return false
	}
	db, err := flowdb.OpenDB(path)
	if err != nil {
		return false
	}
	defer db.Close()
	if isDriverTask(db, t.Slug) || hasDriverBriefRole(t.Slug) {
		return true
	}
	kids, err := flowdb.ChildTasks(db, t.Slug)
	return err == nil && len(kids) > 0
}

func hasDriverBriefRole(slug string) bool {
	root, err := flowRoot()
	if err != nil {
		return false
	}
	b, err := os.ReadFile(filepath.Join(root, "tasks", slug, "brief.md"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(strings.ToLower(line), "role:") {
			continue
		}
		role := strings.TrimSpace(line[len("role:"):])
		fields := strings.Fields(role)
		return len(fields) > 0 && strings.EqualFold(strings.Trim(fields[0], "*,`"), "driver")
	}
	return false
}

const driverPromptReminder = "You are the DRIVER for %s. Stay available for user input. Hand off any self-contained work."

// driverRoleBlock is the context a DRIVER task's session gets, at
// SessionStart, from `flow do --here`, and when the bound task is tagged
// driver mid-session. Full recipe: skill references/delegation.md.
func driverRoleBlock() string {
	return " flow DRIVER task: you own this task's outcome end to end. This chat is where the person reaches you, so keep it free. Hand off any self-contained work to a `flow auto` helper: building, debugging, research, testing, screen checks, PR work. Here: talk, decide, and check results. Write a brief (goal, where, Done when, gates, report " +
		"via flow message, never block waiting for a reply (it reaches your inbox; " +
		"act on inline mail and pop only when a notice asks)) then `flow auto \"<name>\" --slug <s> " +
		"--brief <file>`; list running work by its plain name. " +
		"Keep with the user: the conversation, design and decisions, checking each child's " +
		"result (it names its update note) before reporting, and live/prod applies (children " +
		"plan and gate only). End the turn while children run. When the user returns or child mail arrives, lead with what " +
		"changed (done / blocked / dead children); end any turn that needs the user with a " +
		"numbered \"Needs from you:\" list answerable as \"1 yes, 2 later\". Children cannot " +
		"spawn grandchildren. Recipe: flow skill references/delegation.md." +
		childHarnessesLine()
}

// childHarnessesLine names the harnesses a child can run on, so a driver
// can follow the user's harness preference (delegation.md). Empty with
// one harness present: the block is then unchanged.
func childHarnessesLine() string {
	hs := presentHarnesses()
	if len(hs) < 2 {
		return ""
	}
	names := make([]string, len(hs))
	for i, h := range hs {
		names[i] = string(h.Name())
	}
	return " harnesses available for children: " + strings.Join(names, ", ") +
		" (flow auto … --harness <name>; follow the user's preference)"
}

// roleBlockFor is what a bound session gets: every human-driven session
// is a driver (no tag needed) and gets ONE line pointing at the skill's
// references/driver.md (the rules live there, not in Go); auto runs (so
// delegation never recurses) and playbook runs (frozen brief) get
// nothing. The INTAKE TURN line follows on the first bind/start (first)
// or while the brief still holds the Done-when placeholder.
func roleBlockFor(t *flowdb.Task, first bool) string {
	if isAutoRunSession(t) || t.Kind == "playbook_run" {
		return ""
	}
	path := "references/driver.md in the flow skill"
	if h, err := harnessByName(string(sessionHarness(t))); err == nil {
		if skillMD, err := h.SkillInstallPath(); err == nil {
			path = filepath.Join(filepath.Dir(skillMD), "references", "driver.md") // the session's own install
		}
	}
	blk := " You are the DRIVER for this task: follow references/driver.md (" + path + ")." + childHarnessesLine()
	if first {
		return blk + "\n" + intakeTurnLine
	}
	return blk + intakeTurnBlock(t.Slug)
}

// doneWhenPlaceholder is the driver brief's "Done when" body until the
// user agrees the criteria (skill references/templates.md).
const doneWhenPlaceholder = "*Agree with the user on the first turn.*"

// intakeTurnLine is the deterministic intake stop, so every harness ends
// the intake turn at the proposal instead of building.
const intakeTurnLine = "INTAKE TURN: for large work or a real choice, agree the goal and Done when first. Send clear requests to a helper and end the turn."

// intakeTurnBlock returns intakeTurnLine (on its own line) while slug's
// brief's ## Done when still holds the placeholder, else "".
func intakeTurnBlock(slug string) string {
	root, err := flowRoot()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(root, "tasks", slug, "brief.md"))
	if err != nil {
		return ""
	}
	// Only the ## Done when section counts (a quote under Decisions is history).
	_, done, _ := strings.Cut(string(b), "## Done when")
	if i := strings.Index(done, "\n## "); i >= 0 {
		done = done[:i]
	}
	if !strings.Contains(done, doneWhenPlaceholder) {
		return ""
	}
	return "\n" + intakeTurnLine
}

// notifyParentOfDeadChild posts to the driver's inbox when a child's auto
// run ends dead. A child that crashes never sends its own report, so
// without this the driver would never hear about it. When the parent is
// no longer deliverable (done, archived, gone) the notice goes to the
// human as an FYI instead — a row addressed to a closed task is never
// read (its bus footprint was already cleaned at close-out).
func notifyParentOfDeadChild(db *sql.DB, child *flowdb.Task) {
	notifyParentOfUnclosedChild(db, child, "ended dead")
}

// notifyParentOfEndedChild tells the parent a child exited cleanly (harness
// exit 0 after a normal turn end) without running `flow done`. Not an
// alarm for the human, but the parent delegated work that is not closed.
func notifyParentOfEndedChild(db *sql.DB, child *flowdb.Task) {
	notifyParentOfUnclosedChild(db, child, "exited cleanly")
}

func notifyParentOfUnclosedChild(db *sql.DB, child *flowdb.Task, how string) {
	if !child.ParentSlug.Valid || child.ParentSlug.String == "" {
		return
	}
	parent := child.ParentSlug.String
	body := fmt.Sprintf("auto child %s %s without closing itself; check `flow show task %s` "+
		"and its auto-run log, then re-run or take it over", child.Slug, how, child.Slug)
	m := &flowdb.BusMessage{
		ID: newBusID(), CreatedAt: flowdb.NowISO(), Kind: "message",
		FromAssignee: busUser, FromTaskSlug: child.Slug,
		ToAssignee: busUser, ToTaskSlug: parent, RequireOpenTask: true, Body: body,
	}
	err := flowdb.InsertBusMessage(db, m)
	if errors.Is(err, flowdb.ErrBusRecipientClosed) {
		m.ToTaskSlug, m.RequireOpenTask, m.FYI = "", false, true
		m.Body = fmt.Sprintf("FYI: auto child %s of closed task %s %s without closing itself; "+
			"check `flow show task %s` and its auto-run log", child.Slug, parent, how, child.Slug)
		err = flowdb.InsertBusMessage(db, m)
	}
	if err != nil {
		return
	}
	_ = flowdb.SweepBus(db, time.Now())
}
