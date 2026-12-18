package app

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const alarmClockLabel = "cloud.facets.flow.alarm"

var installAlarmClock = ensureAlarmClock

func ensureAlarmClock(root string) error {
	root, err := filepath.Abs(root)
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
	unlock, err := lockFile(filepath.Join(root, "alarm-install.lock"))
	if err != nil {
		return err
	}
	defer unlock()

	switch runtime.GOOS {
	case "darwin":
		return installLaunchdAlarm(home, root, bin)
	case "linux":
		return installSystemdAlarm(home, root, bin)
	default:
		return fmt.Errorf("alarm clock is unsupported on %s", runtime.GOOS)
	}
}

func installLaunchdAlarm(home, root, bin string) error {
	escape := html.EscapeString
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>alarm</string><string>tick</string></array>
<key>StartInterval</key><integer>60</integer>
<key>EnvironmentVariables</key><dict>
<key>FLOW_ROOT</key><string>%s</string>
<key>HOME</key><string>%s</string>
<key>PATH</key><string>%s</string>
</dict>
<key>StandardOutPath</key><string>%s</string>
<key>StandardErrorPath</key><string>%s</string>
</dict></plist>
`, alarmClockLabel, escape(bin), escape(root), escape(home), escape(os.Getenv("PATH")),
		escape(filepath.Join(root, "alarm-stdout.log")), escape(filepath.Join(root, "alarm-stderr.log")))
	path := filepath.Join(home, "Library", "LaunchAgents", alarmClockLabel+".plist")
	changed, err := writeAlarmUnit(path, plist)
	if err != nil {
		return err
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	target := domain + "/" + alarmClockLabel
	if exec.Command("launchctl", "print", target).Run() == nil {
		if !changed {
			return nil
		}
		if err := runAlarmClockCommand("launchctl", "bootout", target); err != nil {
			return err
		}
	}
	return runAlarmClockCommand("launchctl", "bootstrap", domain, path)
}

func installSystemdAlarm(home, root, bin string) error {
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	unit := filepath.Join(config, "systemd", "user", alarmClockLabel)
	specifierEscape := func(value string) string { return strings.ReplaceAll(value, "%", "%%") }
	quote := func(value string) string { return strconv.Quote(specifierEscape(value)) }
	service := fmt.Sprintf(`[Service]
Type=oneshot
ExecStart=:%s alarm tick
Environment=%s %s %s
StandardOutput=append:%s
StandardError=append:%s
`, quote(bin), quote("FLOW_ROOT="+root), quote("HOME="+home), quote("PATH="+os.Getenv("PATH")),
		specifierEscape(filepath.Join(root, "alarm-stdout.log")), specifierEscape(filepath.Join(root, "alarm-stderr.log")))
	timer := `[Timer]
OnActiveSec=60s
OnUnitActiveSec=60s
AccuracySec=1s

[Install]
WantedBy=timers.target
`
	if _, err := writeAlarmUnit(unit+".service", service); err != nil {
		return err
	}
	if _, err := writeAlarmUnit(unit+".timer", timer); err != nil {
		return err
	}
	return runAlarmClockCommand("systemctl", "--user", "enable", "--now", alarmClockLabel+".timer")
}

func writeAlarmUnit(path, contents string) (bool, error) {
	prev, err := os.ReadFile(path)
	if err == nil && bytes.Equal(prev, []byte(contents)) {
		return false, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	f, err := os.CreateTemp(dir, ".flow-alarm-*")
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

func runAlarmClockCommand(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
