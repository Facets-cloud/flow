package app

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"flow/internal/flowdb"
)

func TestAntigravityTmuxWake(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, footer string
		busy, stale          bool
		enters               int
	}{
		{name: "idle", enters: 1},
		{name: "paste burst", enters: 2},
		{name: "draft", prompt: "> half typed"},
		{name: "dialog", footer: "enter Confirm"},
		{name: "busy", busy: true},
		{name: "stale pane", stale: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := wakeSetup(t)
			host := tmuxHost{Kind: "tmux", Thread: "sid-w", Socket: "test", Session: "$0", Pane: "%0", PID: 1234, ServerPID: 5678}
			hostJSON, _ := json.Marshal(host)
			if _, err := db.Exec("UPDATE tasks SET harness='antigravity',session_host=? WHERE slug='w'", string(hostJSON)); err != nil {
				t.Fatal(err)
			}
			state := flowdb.SessionIdle
			if tc.busy {
				state = flowdb.SessionBusy
			}
			if err := flowdb.SetSessionState(db, "w", state, time.Now()); err != nil {
				t.Fatal(err)
			}
			oldRunner := runHostTmux
			t.Cleanup(func() { runHostTmux = oldRunner })
			prompt, footer := tc.prompt, tc.footer
			if prompt == "" {
				prompt = "> Auto mode: edits & safe commands auto-approved (shift+tab to cycle)"
			}
			if footer == "" {
				footer = "? for shortcuts                        auto · Gemini 4 Hydrogen · high"
			}
			bar := strings.Repeat("─", 120)
			var notice string
			pasted, enters := 0, 0
			runHostTmux = func(socket string, args ...string) (string, error) {
				if socket != host.Socket {
					t.Fatalf("socket = %q", socket)
				}
				identity := "$0 %0 1234 0 5678"
				if tc.stale {
					identity = "$0 %0 9999 0 5678"
				}
				switch args[0] {
				case "display-message":
					if args[len(args)-1] == hostFormat {
						return identity, nil
					}
					return identity + " 2 1 40 120 0 0 0", nil
				case "capture-pane":
					return bar + "\n" + prompt + "\n" + bar + "\n" + footer + "\n", nil
				case "load-buffer":
					data, err := os.ReadFile(args[len(args)-1])
					if err != nil {
						t.Fatal(err)
					}
					notice = string(data)
				case "if-shell":
					if strings.Contains(strings.Join(args, " "), "paste-buffer") {
						pasted++
						prompt = "> " + strings.ReplaceAll(notice, "\n", "\n  ")
						footer = "                                      auto · Gemini 4 Hydrogen · high"
					} else if strings.Contains(strings.Join(args, " "), "send-keys") {
						enters++
						if enters == tc.enters {
							prompt, footer = ">", "esc to cancel               auto · Gemini 4 Hydrogen · high"
							hookSessionID = "sid-w"
							recordHarnessEventOrigin(evTurnStart, hookPayload{SessionID: "sid-w", Prompt: notice}, "wake")
							hookSessionID = ""
						}
					}
				case "delete-buffer":
				default:
					t.Fatalf("unexpected tmux command %q", args)
				}
				return "", nil
			}

			sendTo(t, "w", "news")
			if enters != tc.enters || pasted > 1 || (tc.enters > 0 && pasted != 1) || (tc.enters == 0 && pasted != 0) {
				t.Fatalf("paste=%d Enter=%d, want Enter=%d", pasted, enters, tc.enters)
			}
			if n, _ := flowdb.PendingCountForTask(db, "w"); n != 1 {
				t.Fatalf("transport changed pending count to %d before prompt ack", n)
			}
			if tc.enters > 0 {
				if !regexp.MustCompile(`(?m)^> news$`).MatchString(notice) {
					t.Fatalf("unexpected notice %q", notice)
				}
				ackWakePrompt(db, "w", "sid-w", notice)
				if n, _ := flowdb.PendingCountForTask(db, "w"); n != 0 {
					t.Fatalf("prompt ack left %d pending", n)
				}
			}
		})
	}
}
