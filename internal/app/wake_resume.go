package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"flow/internal/flowdb"
)

const defaultWakeBudget = 6

func wakeBudget() int {
	if n, err := strconv.Atoi(os.Getenv("FLOW_WAKE_BUDGET")); err == nil && n > 0 {
		return n
	}
	return defaultWakeBudget
}

func logWakeAttempt(db *sql.DB, a flowdb.WakeAttempt) {
	if err := flowdb.RecordWakeAttempt(db, a); err != nil {
		fmt.Fprintf(os.Stderr, "warning: record wake attempt: %v\n", err)
	}
}

// wakeResume handles the explicit --wake on a message. Live tasks use the
// ordinary bus path and only Down tasks are candidates for a new process.
func wakeResume(db *sql.DB, message *flowdb.BusMessage) string {
	slug := message.ToTaskSlug
	sender := busSender{Assignee: message.FromAssignee, TaskSlug: message.FromTaskSlug}
	a := flowdb.WakeAttempt{At: time.Now(), Sender: sender.identity(), SenderTask: sender.TaskSlug, Recipient: slug}
	record := func(outcome, reason string) string {
		a.Outcome, a.Reason = outcome, reason
		logWakeAttempt(db, a)
		return reason
	}
	t, err := flowdb.GetTask(db, slug)
	if err != nil || t == nil {
		return record("rejected", "wake: no such task")
	}
	if t.Status != "in-progress" || t.ArchivedAt.Valid {
		return record("queued", "wake: not resumed (task is not active)")
	}
	claim, msg := claimWakeResume(db, t)
	if claim == "" {
		if pushed := wakeResults[message.ID]; pushed.Woke {
			a.Outcome, a.Reason = "pushed", pushed.String()
			logWakeAttempt(db, a)
			return msg
		}
		return record("queued", msg)
	}
	keepClaim := false
	defer func() {
		if !keepClaim {
			_ = os.Remove(claim)
		}
	}()
	id, notices, err := flowdb.ReserveWakeResume(db, &a, wakeBudget(), func(reason string, user, toSender bool) []*flowdb.BusMessage {
		var rows []*flowdb.BusMessage
		if user {
			rows = append(rows, wakeSystemMail(busUser, "", reason))
		}
		if toSender {
			rows = append(rows, wakeSystemMail(sender.Assignee, sender.TaskSlug, reason))
		}
		return rows
	})
	if err != nil {
		return record("failed", "wake: could not check resume limits: "+err.Error())
	}
	for _, m := range notices {
		maybeDispatch(m)
	}
	if a.Outcome != "starting" {
		return "wake: " + a.Reason + "; mail queued"
	}
	outcome, reason := launchWakeResume(db, t, message.ID)
	if err := flowdb.FinishWakeAttempt(db, id, outcome, reason); err != nil {
		fmt.Fprintf(os.Stderr, "warning: update wake attempt: %v\n", err)
	}
	// The auto supervisor is recorded before cmdDo returns. Background
	// launches still need the grace period for their first harness hook.
	keepClaim = outcome == "resumed" && !hasAutoHistory(t)
	return reason
}

func hasAutoHistory(t *flowdb.Task) bool {
	return t.Kind == "auto" || t.AutoRunStatus.Valid || t.AutoRunStarted.Valid
}

func launchWakeResume(db *sql.DB, t *flowdb.Task, triggerID string) (string, string) {
	slug := t.Slug
	quiet := suppressesAutoWake(db, slug)
	if hasAutoHistory(t) {
		args := []string{slug, "--auto"}
		if !quiet {
			args = append(args, "--with", autoWakeNotice(db, slug, triggerID))
		}
		if rc := doTask(args, true); rc != 0 {
			return "failed", fmt.Sprintf("wake: resume failed (flow do %s --auto exited %d)", slug, rc)
		}
		return "resumed", "wake: resumed " + slug + " as an auto run"
	}

	// Inline background delivery is already built by flow do. Count-only
	// delivery still needs the original kickoff instruction.
	inject := ""
	if !quiet && !inlineWakeEnabled() {
		n, _ := flowdb.PendingCountForTask(db, slug)
		inject = wakeNotice(n)
	}
	if rc := doBackgroundResume(slug, inject); rc != 0 {
		return "failed", fmt.Sprintf("wake: resume failed (flow do %s --bg exited %d)", slug, rc)
	}
	if quiet {
		return "resumed", "wake: resumed " + slug + " in the background"
	}
	return "resumed", "wake: resumed " + slug + " in the background to read its mail"
}

// Include the wake's triggering message even when earlier unread mail
// fills the inline batch. The displaced row remains pending for pop.
func autoWakeNotice(db *sql.DB, slug, triggerID string) string {
	batch := pendingWakeBatch(db, slug)
	if batch.inline && len(batch.rows) == wakeInlineLimit && !slices.ContainsFunc(batch.rows, func(m *flowdb.BusMessage) bool {
		return m.ID == triggerID
	}) {
		if m, err := flowdb.GetBusMessageByID(db, triggerID); err == nil && m != nil && m.ToTaskSlug == slug && m.Status == "pending" {
			batch.rows[len(batch.rows)-1] = m
		}
	}
	return batch.notice()
}

func wakeSystemMail(assignee, slug, body string) *flowdb.BusMessage {
	return &flowdb.BusMessage{
		ID: newBusID(), CreatedAt: flowdb.NowISO(), Kind: "message",
		FromAssignee: "flow", ToAssignee: assignee, ToTaskSlug: slug, Body: body,
		Urgent: slug == "" && assignee == busUser,
	}
}

func cmdWakeLog(args []string) int {
	fs := flagSet("wake log")
	asJSON := fs.Bool("json", false, "output the wake log as JSON")
	fs.Usage = func() { fmt.Fprintln(os.Stderr, "usage: flow wake log [<task>] [--json]") }
	var recipient string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		recipient, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if recipient == "" && fs.NArg() == 1 {
		recipient = fs.Arg(0)
	} else if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	if err := printWakeLog(recipient, *asJSON); err != nil {
		fmt.Fprintf(os.Stderr, "error: flow wake log: %v\n", err)
		return 1
	}
	return 0
}

func printWakeLog(recipient string, asJSON bool) error {
	db, err := openBusDB()
	if err != nil {
		return err
	}
	defer db.Close()
	attempts, err := flowdb.ListWakeAttempts(db, recipient)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(attempts)
	}
	for _, a := range attempts {
		fmt.Printf("%s  %s -> %s  %s  %s\n", a.At.Format(time.RFC3339Nano), a.Sender, a.Recipient, a.Outcome, a.Reason)
	}
	return nil
}
