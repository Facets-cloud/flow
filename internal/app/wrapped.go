package app

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"flow/internal/flowdb"
)

// defaultWrappedURL is the Flow Wrapped site; FLOW_WRAPPED_URL or --url
// override it.
const defaultWrappedURL = "https://wrapped.skoop.run"

// openURL opens a URL in the default browser. Tests replace it so no
// browser is ever opened.
var openURL = func(u string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	return exec.Command(name, u).Run()
}

// gitUserName returns `git config user.name`, or "" when unset. Tests
// replace it.
var gitUserName = func() string {
	out, err := exec.Command("git", "config", "user.name").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// wrappedPayload is payload contract v1 (projects/flow-wrapped/payload-v1.md).
// Only aggregates, project slugs and a first name: never names, briefs,
// paths or session ids.
type wrappedPayload struct {
	V             int            `json:"v"`
	Year          int            `json:"year"`
	Name          string         `json:"name"`
	Tasks         int            `json:"tasks"`
	Done          int            `json:"done"`
	ActiveDays    int            `json:"activeDays"`
	BiggestDay    wrappedDay     `json:"biggestDay"`
	Projects      [][]any        `json:"projects"`
	Months        [12]int        `json:"months"`
	PeakHour      int            `json:"peakHour"`
	PeakDay       string         `json:"peakDay"`
	Harness       [][]any        `json:"harness"`
	AutoRuns      int            `json:"autoRuns"`
	Delegated     int            `json:"delegated"`
	AgentMessages int            `json:"agentMessages"`
	Night         wrappedNight   `json:"night"`
	Persona       wrappedPersona `json:"persona"`
}

type wrappedDay struct {
	Date  string `json:"date"`
	Tasks int    `json:"tasks"`
}

type wrappedNight struct {
	Tasks  int    `json:"tasks"`
	Latest string `json:"latest,omitempty"`
}

type wrappedPersona struct {
	Name string `json:"name"`
	Line string `json:"line"`
}

// wrappedTask is the per-task slice of flow.db the recap needs.
type wrappedTask struct {
	created   time.Time
	done      bool
	project   string
	delegated bool
	autoRun   bool
	harness   string
}

func cmdWrapped(args []string) int {
	fs := flagSet("wrapped")
	year := fs.Int("year", time.Now().Year(), "recap year")
	name := fs.String("name", "", "first name shown on the recap (default: git user.name, else $USER)")
	print := fs.Bool("print", false, "print the payload JSON instead of opening the site")
	out := fs.String("out", "", "write the payload JSON to this file instead of opening the site")
	noOpen := fs.Bool("no-open", false, "print the recap URL without opening it")
	base := fs.String("url", "", "site base URL (default $FLOW_WRAPPED_URL, else "+defaultWrappedURL+")")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "error: unexpected argument %q\n", fs.Arg(0))
		return 2
	}

	dbPath, err := flowDBPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	db, err := flowdb.OpenReadOnly(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: open db: %v\n", err)
		return 1
	}
	defer db.Close()

	tasks, msgs, err := loadWrapped(db)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	p := buildWrapped(tasks, msgs, *year, time.Local)
	if p.Tasks < 10 {
		fmt.Printf("Only %d tasks in %d — not enough for a Wrapped yet. Come back after a few more.\n", p.Tasks, *year)
		return 0
	}
	p.Name = wrappedName(*name)

	if *print || *out != "" {
		js, _ := json.MarshalIndent(p, "", "  ")
		if *out != "" {
			if err := os.WriteFile(*out, append(js, '\n'), 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			fmt.Printf("wrapped payload written: %s\n", *out)
		}
		if *print {
			fmt.Println(string(js))
		}
		return 0
	}

	u, err := wrappedURL(p, *base)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if *noOpen {
		fmt.Println(u)
		return 0
	}
	fmt.Printf("opening your %d Flow Wrapped (data stays in the URL fragment, never sent to a server):\n%s\n", *year, u)
	if err := openURL(u); err != nil {
		fmt.Fprintf(os.Stderr, "error: open browser: %v (open the URL above yourself)\n", err)
		return 1
	}
	return 0
}

// wrappedURL builds <base>/story.html#d=<base64url(JSON), no padding>.
func wrappedURL(p wrappedPayload, base string) (string, error) {
	if base == "" {
		base = os.Getenv("FLOW_WRAPPED_URL")
	}
	if base == "" {
		base = defaultWrappedURL
	}
	js, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(base, "/") + "/story.html#d=" + base64.RawURLEncoding.EncodeToString(js), nil
}

func wrappedName(flagName string) string {
	n := flagName
	if n == "" {
		n = gitUserName()
	}
	if n == "" {
		n = os.Getenv("USER")
	}
	if f := strings.Fields(n); len(f) > 0 && flagName == "" {
		return f[0]
	}
	return strings.TrimSpace(n)
}

// tableColumns returns the column names of table ({} when it is absent),
// so the recap reads any historical flow.db shape without migrating it.
func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, fmt.Errorf("table_info(%s): %w", table, err)
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		cols[n] = true
	}
	return cols, rows.Err()
}

// loadWrapped reads every live task and every bus message timestamp
// (zero time = message table has no created_at).
func loadWrapped(db *sql.DB) ([]wrappedTask, []time.Time, error) {
	cols, err := tableColumns(db, "tasks")
	if err != nil {
		return nil, nil, err
	}
	col := func(c string) string {
		if cols[c] {
			return c
		}
		return "NULL"
	}
	// NULL harness means claude (see flowdb.Task.Harness); legacy DBs kept
	// it in session_provider.
	q := fmt.Sprintf(`SELECT created_at, status, COALESCE(project_slug, ''),
		%s IS NOT NULL, %s IS NOT NULL, COALESCE(%s, %s, 'claude')
		FROM tasks`, col("parent_slug"), col("auto_run_status"), col("harness"), col("session_provider"))
	if cols["deleted_at"] {
		q += ` WHERE deleted_at IS NULL`
	}
	rows, err := db.Query(q)
	if err != nil {
		return nil, nil, fmt.Errorf("read tasks: %w", err)
	}
	defer rows.Close()
	var tasks []wrappedTask
	for rows.Next() {
		var created, status string
		var t wrappedTask
		if err := rows.Scan(&created, &status, &t.project, &t.delegated, &t.autoRun, &t.harness); err != nil {
			return nil, nil, err
		}
		if t.created, err = time.Parse(time.RFC3339, created); err != nil {
			continue // unparseable timestamp: can't place it in a year
		}
		t.done = status == "done"
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	mcols, err := tableColumns(db, "bus_messages")
	if err != nil || len(mcols) == 0 {
		return tasks, nil, err
	}
	var msgs []time.Time
	if !mcols["created_at"] {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM bus_messages`).Scan(&n); err != nil {
			return nil, nil, err
		}
		return tasks, make([]time.Time, n), nil
	}
	mrows, err := db.Query(`SELECT created_at FROM bus_messages`)
	if err != nil {
		return nil, nil, fmt.Errorf("read bus_messages: %w", err)
	}
	defer mrows.Close()
	for mrows.Next() {
		var s string
		if err := mrows.Scan(&s); err != nil {
			return nil, nil, err
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			msgs = append(msgs, t)
		}
	}
	return tasks, msgs, mrows.Err()
}

var harnessLabels = map[string]string{"claude": "Claude Code", "codex": "Codex", "prx": "Praxis", "praxis": "Praxis"}

var personaLines = map[string]string{
	"Night Shift":        "Your best work happens while the world is asleep.",
	"The Conductor":      "You don't do the work. You run the orchestra that does.",
	"The Deep Diver":     "One project, all in. You went deep while others skimmed.",
	"The Juggler":        "So many projects in the air, and you never dropped one.",
	"The Steady Shipper": "Day in, day out, you shipped.",
}

// buildWrapped aggregates the tasks created in year (local time in loc)
// into payload v1. msgs holds bus message times; a zero time (table
// without created_at) counts toward every year.
func buildWrapped(all []wrappedTask, msgs []time.Time, year int, loc *time.Location) wrappedPayload {
	p := wrappedPayload{V: 1, Year: year, Projects: [][]any{}, Harness: [][]any{}}
	days := map[string]int{}
	projects := map[string]int{}
	harness := map[string]int{}
	var hours [24]int
	var weekdays [7]int
	latestNight := -1
	for _, t := range all {
		lt := t.created.In(loc)
		if lt.Year() != year {
			continue
		}
		p.Tasks++
		if t.done {
			p.Done++
		}
		days[lt.Format("2006-01-02")]++
		if t.project != "" {
			projects[t.project]++
		}
		p.Months[lt.Month()-1]++
		hours[lt.Hour()]++
		weekdays[lt.Weekday()]++
		h := strings.ToLower(strings.TrimSpace(t.harness))
		if h == "" {
			h = "claude" // empty harness means claude, like NULL
		}
		label, ok := harnessLabels[h]
		if !ok {
			label = strings.ToUpper(h[:1]) + h[1:]
		}
		harness[label]++
		if t.autoRun {
			p.AutoRuns++
		}
		if t.delegated {
			p.Delegated++
		}
		if lt.Hour() < 4 {
			p.Night.Tasks++
			if m := lt.Hour()*60 + lt.Minute(); m > latestNight {
				latestNight = m
			}
		}
	}
	for _, m := range msgs {
		if m.IsZero() || m.In(loc).Year() == year {
			p.AgentMessages++
		}
	}
	p.ActiveDays = len(days)
	if latestNight >= 0 {
		p.Night.Latest = time.Date(2000, 1, 1, latestNight/60, latestNight%60, 0, 0, time.UTC).Format("3:04 PM")
	}
	// Ties go to the earliest day / hour / weekday so output is stable.
	var bestDay string
	for d, n := range days {
		if n > p.BiggestDay.Tasks || (n == p.BiggestDay.Tasks && d < bestDay) {
			bestDay, p.BiggestDay.Tasks = d, n
		}
	}
	if bd, err := time.Parse("2006-01-02", bestDay); err == nil {
		p.BiggestDay.Date = bd.Format("Jan 2")
	}
	for h := range hours {
		if hours[h] > hours[p.PeakHour] {
			p.PeakHour = h
		}
	}
	peakDay := 0
	for d := range weekdays {
		if weekdays[d] > weekdays[peakDay] {
			peakDay = d
		}
	}
	p.PeakDay = time.Weekday(peakDay).String()

	projList := sortedCounts(projects)
	busyProjects := 0
	for _, kv := range projList {
		if kv[1].(int) >= 10 {
			busyProjects++
		}
	}
	if len(projList) > 5 {
		projList = projList[:5]
	}
	p.Projects = projList
	p.Harness = sortedCounts(harness)

	switch {
	case p.Tasks == 0:
		p.Persona.Name = "The Steady Shipper"
	case p.PeakHour >= 22 || p.PeakHour < 4:
		p.Persona.Name = "Night Shift"
	case float64(p.Delegated)/float64(p.Tasks) >= 0.3:
		p.Persona.Name = "The Conductor"
	case len(projList) > 0 && float64(projList[0][1].(int))/float64(p.Tasks) >= 0.4:
		p.Persona.Name = "The Deep Diver"
	case busyProjects >= 8:
		p.Persona.Name = "The Juggler"
	default:
		p.Persona.Name = "The Steady Shipper"
	}
	p.Persona.Line = personaLines[p.Persona.Name]
	return p
}

// sortedCounts turns counts into [name, n] pairs, n desc then name asc,
// dropping zeros.
func sortedCounts(m map[string]int) [][]any {
	out := make([][]any, 0, len(m))
	for k, n := range m {
		if n > 0 {
			out = append(out, []any{k, n})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i][1].(int), out[j][1].(int)
		if a != b {
			return a > b
		}
		return out[i][0].(string) < out[j][0].(string)
	})
	return out
}
