package app

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func reminderClockLabel(root string) string {
	sum := sha256.Sum256([]byte(root))
	return fmt.Sprintf("cloud.facets.flow.remind.%x", sum[:4])
}

var installReminderClock = ensureReminderClock

func ensureReminderClock(root string) error {
	if testing.Testing() {
		return nil
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	bin := flowBinPath()
	if !filepath.IsAbs(bin) {
		return fmt.Errorf("cannot locate absolute flow binary path: %q", bin)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	unlock, err := lockFile(filepath.Join(root, "reminder-install.lock"))
	if err != nil {
		return err
	}
	defer unlock()

	switch runtime.GOOS {
	case "darwin":
		return installLaunchdReminder(home, root, bin)
	case "linux":
		return installSystemdReminder(home, root, bin)
	default:
		return fmt.Errorf("reminder clock is unsupported on %s", runtime.GOOS)
	}
}

func installLaunchdReminder(home, root, bin string) error {
	label := reminderClockLabel(root)
	escape := html.EscapeString
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>__remind-tick</string></array>
<key>StartInterval</key><integer>60</integer>
<key>EnvironmentVariables</key><dict>
<key>FLOW_ROOT</key><string>%s</string>
<key>HOME</key><string>%s</string>
<key>PATH</key><string>%s</string>
</dict>
<key>StandardOutPath</key><string>%s</string>
<key>StandardErrorPath</key><string>%s</string>
</dict></plist>
`, label, escape(bin), escape(root), escape(home), escape(os.Getenv("PATH")),
		escape(filepath.Join(root, "reminder-stdout.log")), escape(filepath.Join(root, "reminder-stderr.log")))
	path := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
	changed, err := writeReminderUnit(path, plist)
	if err != nil {
		return err
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	target := domain + "/" + label
	if exec.Command("launchctl", "print", target).Run() == nil {
		if !changed {
			return nil
		}
		if err := runReminderClockCommand("launchctl", "bootout", target); err != nil {
			return err
		}
	}
	return runReminderClockCommand("launchctl", "bootstrap", domain, path)
}

func installSystemdReminder(home, root, bin string) error {
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	label := reminderClockLabel(root)
	unit := filepath.Join(config, "systemd", "user", label)
	specifierEscape := func(value string) string { return strings.ReplaceAll(value, "%", "%%") }
	quote := func(value string) string { return strconv.Quote(specifierEscape(value)) }
	service := fmt.Sprintf(`[Service]
Type=oneshot
ExecStart=:%s __remind-tick
Environment=%s %s
Environment=%s
StandardOutput=append:%s
StandardError=append:%s
`, quote(bin), quote("FLOW_ROOT="+root), quote("HOME="+home), quote("PATH="+os.Getenv("PATH")),
		specifierEscape(filepath.Join(root, "reminder-stdout.log")), specifierEscape(filepath.Join(root, "reminder-stderr.log")))
	timer := `[Timer]
OnActiveSec=60s
OnUnitActiveSec=60s
AccuracySec=1s

[Install]
WantedBy=timers.target
`
	serviceChanged, err := writeReminderUnit(unit+".service", service)
	if err != nil {
		return err
	}
	timerChanged, err := writeReminderUnit(unit+".timer", timer)
	if err != nil {
		return err
	}
	if !serviceChanged && !timerChanged && exec.Command("systemctl", "--user", "is-active", "--quiet", label+".timer").Run() == nil {
		return nil
	}
	return runReminderClockCommand("systemctl", "--user", "enable", "--now", label+".timer")
}

// Keep the installed PATH until another job setting actually changes.
var reminderPATHLine = regexp.MustCompile(`(?m)^(<key>PATH</key><string>[\s\S]*?</string>|Environment="PATH=.*")\n`)

func writeReminderUnit(path, contents string) (bool, error) {
	prev, err := os.ReadFile(path)
	if err == nil && bytes.Equal(reminderPATHLine.ReplaceAll(prev, nil), reminderPATHLine.ReplaceAll([]byte(contents), nil)) {
		return false, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	f, err := os.CreateTemp(dir, ".flow-reminder-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.WriteString(contents)
	if closeErr := f.Close(); writeErr != nil || closeErr != nil {
		return false, errors.Join(writeErr, closeErr)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return false, err
	}
	return true, nil
}

func runReminderClockCommand(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
