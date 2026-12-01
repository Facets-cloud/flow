package antigravity

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"flow/internal/harness"
)

const testID = "39a7c242-acba-4090-a8a3-0ebf47071c8f"

func withHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func stubProbe(t *testing.T, fn func(string, harness.LaunchOpts) ([]byte, error)) {
	t.Helper()
	orig := ProbeRunner
	t.Cleanup(func() { ProbeRunner = orig })
	ProbeRunner = fn
}

func TestIdentity(t *testing.T) {
	h := New()
	if h.Name() != harness.NameAntigravity || h.Binary() != "agy" || h.SessionIDEnvVar() != "ANTIGRAVITY_CONVERSATION_ID" {
		t.Errorf("identity = %s/%s/%s", h.Name(), h.Binary(), h.SessionIDEnvVar())
	}
	if err := h.ValidateSessionID(testID); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"", "nope", strings.ToUpper(testID), "../" + testID} {
		if h.ValidateSessionID(bad) == nil {
			t.Errorf("ValidateSessionID(%q) accepted", bad)
		}
	}
}

func TestNewSessionIDFromJSONResult(t *testing.T) {
	withHome(t)
	var gotDir string
	var gotOpts harness.LaunchOpts
	stubProbe(t, func(dir string, o harness.LaunchOpts) ([]byte, error) {
		gotDir, gotOpts = dir, o
		return []byte(`{"status":"SUCCESS","response":"OK","conversation_id":"` + strings.ToUpper(testID) + `"}`), nil
	})
	got, err := New().NewSessionID("/work", harness.LaunchOpts{Model: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	if got != testID || gotDir != "/work" || gotOpts.Model != "m1" {
		t.Errorf("id=%q dir=%q opts=%+v", got, gotDir, gotOpts)
	}
}

func TestNewSessionIDFindsNestedAndStreamID(t *testing.T) {
	withHome(t)
	for name, out := range map[string]string{
		"camel nested": `{"result":{"conversationId":"` + testID + `"}}`,
		"stream":       "{\"type\":\"init\"}\n{\"type\":\"result\",\"session_id\":\"" + testID + "\"}\n",
	} {
		stubProbe(t, func(string, harness.LaunchOpts) ([]byte, error) { return []byte(out), nil })
		got, err := New().NewSessionID("", harness.LaunchOpts{})
		if err != nil || got != testID {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
}

func TestNewSessionIDFallsBackToNewConversationFile(t *testing.T) {
	home := withHome(t)
	conv := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	old := "0796b24c-02d1-4b9f-bc25-5ea9bde779fc"
	os.WriteFile(filepath.Join(conv, old+".db"), nil, 0o644)
	stubProbe(t, func(string, harness.LaunchOpts) ([]byte, error) {
		os.WriteFile(filepath.Join(conv, testID+".db"), nil, 0o644)
		return []byte(`{"status":"SUCCESS","response":"OK"}`), nil
	})
	got, err := New().NewSessionID("", harness.LaunchOpts{})
	if err != nil || got != testID {
		t.Fatalf("got %q, %v", got, err)
	}
	// No id in the output and nothing new on disk: refuse.
	stubProbe(t, func(string, harness.LaunchOpts) ([]byte, error) { return []byte(`{}`), nil })
	if _, err := New().NewSessionID("", harness.LaunchOpts{}); err == nil {
		t.Error("minted an id from nothing")
	}
	stubProbe(t, func(string, harness.LaunchOpts) ([]byte, error) { return nil, errors.New("not installed") })
	if _, err := New().NewSessionID("", harness.LaunchOpts{}); err == nil {
		t.Error("swallowed the probe error")
	}
}

func TestProbeArgv(t *testing.T) {
	got := probeArgv(harness.LaunchOpts{Model: "gemini-4", Effort: "low"})
	want := []string{"-p", probePrompt, "--output-format", "json", "--model", "gemini-4", "--effort", "low"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("probeArgv=%q, want %q", got, want)
	}
	for _, a := range got {
		if a == "--dangerously-skip-permissions" {
			t.Error("the probe must not skip permissions")
		}
	}
}

func TestCommands(t *testing.T) {
	h := New()
	if got, want := h.LaunchCmd(testID, "work", harness.LaunchOpts{}), "agy --conversation "+testID+" -i 'work'"; got != want {
		t.Errorf("LaunchCmd=%q, want %q", got, want)
	}
	got := h.LaunchCmd(testID, "work", harness.LaunchOpts{SkipPermissions: true, Model: "m", Effort: "high", Inject: "extra"})
	want := "agy --dangerously-skip-permissions --model 'm' --effort 'high' --conversation " + testID + " -i 'work\n\n" + harness.InjectionMarker + "\nextra'"
	if got != want {
		t.Errorf("LaunchCmd opts=%q, want %q", got, want)
	}
	if got, want := h.ResumeCmd(testID, harness.LaunchOpts{}), "agy --conversation "+testID; got != want {
		t.Errorf("ResumeCmd=%q, want %q", got, want)
	}
	if got := h.ResumeCmd(testID, harness.LaunchOpts{Inject: "follow up"}); !strings.HasSuffix(got, " -i '"+harness.InjectionMarker+"\nfollow up'") {
		t.Errorf("ResumeCmd inject=%q", got)
	}
}

func TestAutoRunArgv(t *testing.T) {
	got := New().AutoRunArgv(testID, "go", harness.LaunchOpts{SkipPermissions: true, Inject: "x", Model: "m", LastMessagePath: "/tmp/last"})
	want := []string{"agy", "--conversation", testID, "--dangerously-skip-permissions", "--model", "m", "-p", "go\n\n" + harness.InjectionMarker + "\nx"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("AutoRunArgv=%q, want %q", got, want)
	}
}

func TestSkipPermissionsRun(t *testing.T) {
	orig := SkipPermissionsRunner
	t.Cleanup(func() { SkipPermissionsRunner = orig })
	var gotPrompt string
	SkipPermissionsRunner = func(p string, _ harness.LaunchOpts) error { gotPrompt = p; return nil }
	if err := New().SkipPermissionsRun("sweep", harness.LaunchOpts{}); err != nil || gotPrompt != "sweep" {
		t.Errorf("SkipPermissionsRun: %q %v", gotPrompt, err)
	}
	if got, want := skipPermissionsArgv("sweep", harness.LaunchOpts{Effort: "low"}), []string{"-p", "sweep", "--dangerously-skip-permissions", "--effort", "low"}; !reflect.DeepEqual(got, want) {
		t.Errorf("skipPermissionsArgv=%q, want %q", got, want)
	}
	if err := harness.CheckModelOpts(New(), "gemini-4", "high"); err != nil {
		t.Errorf("CheckModelOpts: %v", err)
	}
}

func TestLiveSessionIDs(t *testing.T) {
	orig := PSRunner
	t.Cleanup(func() { PSRunner = orig })
	other := "0796b24c-02d1-4b9f-bc25-5ea9bde779fc"
	PSRunner = func() ([]byte, error) {
		return []byte(strings.Join([]string{
			"  PID COMMAND",
			"  101 agy --conversation " + testID + " -i hello",
			"  102 /Users/x/.local/bin/agy --dangerously-skip-permissions --conversation=" + strings.ToUpper(testID) + " -p go",
			"  103 agy -r " + other,
			"  104 vim notes-about-agy --conversation " + other, // not agy itself
			"  105 codex resume " + other,
		}, "\n")), nil
	}
	got, err := New().LiveSessionIDs()
	if err != nil {
		t.Fatal(err)
	}
	if got[testID] != 2 || got[other] != 1 || len(got) != 2 {
		t.Errorf("LiveSessionIDs=%v", got)
	}
}

func TestValidateSession(t *testing.T) {
	home := withHome(t)
	h := New()
	if h.ValidateSession("/anywhere", testID) == nil {
		t.Error("ValidateSession accepted a missing conversation")
	}
	conv := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
	os.MkdirAll(conv, 0o755)
	os.WriteFile(filepath.Join(conv, testID+".db"), nil, 0o644)
	if err := h.ValidateSession("/anywhere", testID); err != nil {
		t.Errorf("ValidateSession: %v", err)
	}
}

func TestSkillInstall(t *testing.T) {
	home := withHome(t)
	h := New()
	p, err := h.SkillInstallPath()
	if err != nil || p != filepath.Join(home, ".gemini", "config", "skills", "flow", "SKILL.md") {
		t.Fatalf("SkillInstallPath=%q %v", p, err)
	}
	files := fstest.MapFS{"SKILL.md": {Data: []byte("skill")}, "references/x.md": {Data: []byte("ref")}}
	if err := h.InstallSkill(files); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(p), "references", "x.md")); string(b) != "ref" {
		t.Errorf("reference not installed: %q", b)
	}
	if v, _ := h.SkillVersionPath(); v != filepath.Join(filepath.Dir(p), "VERSION") {
		t.Errorf("SkillVersionPath=%q", v)
	}
	if err := h.UninstallSkill(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
		t.Error("skill dir survived uninstall")
	}
}

func readHooksFile(t *testing.T, home string) map[string]map[string][]map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "plugins", "flow", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]map[string][]map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestHooksPluginInstallAndUninstall(t *testing.T) {
	home := withHome(t)
	h := New()
	steps := []struct {
		install func(string) (bool, error)
		cmd     string
	}{
		{h.InstallSessionStartHook, "flow hook session-start"},
		{h.InstallUserPromptSubmitHook, "flow hook user-prompt-submit"},
		{h.InstallPreToolUseHook, "flow hook pre-tool-use"},
		{h.InstallStopHook, "flow hook stop"},
	}
	for _, s := range steps {
		if added, err := s.install(s.cmd); err != nil || !added {
			t.Fatalf("install %s: added=%v err=%v", s.cmd, added, err)
		}
		if added, _ := s.install(s.cmd); added {
			t.Errorf("install %s twice re-added it", s.cmd)
		}
	}
	if added, err := h.InstallPostToolUseHook("flow hook post-tool-use"); added || err != nil {
		t.Errorf("PostToolUse is retired: added=%v err=%v", added, err)
	}
	m := readHooksFile(t, home)
	flow := m["flow"]
	cmds := func(ev string) []string {
		var out []string
		for _, hh := range flow[ev] {
			out = append(out, hh["command"].(string))
			if hh["type"] != "command" || hh["timeout"].(float64) != hookTimeout {
				t.Errorf("%s handler shape: %v", ev, hh)
			}
		}
		return out
	}
	if got := cmds("SessionStart"); !reflect.DeepEqual(got, []string{"flow hook session-start"}) {
		t.Errorf("SessionStart=%v", got)
	}
	if got := cmds("PreInvocation"); !reflect.DeepEqual(got, []string{"flow hook user-prompt-submit", "flow hook pre-tool-use"}) {
		t.Errorf("PreInvocation=%v", got)
	}
	if got := cmds("Stop"); !reflect.DeepEqual(got, []string{"flow hook stop"}) {
		t.Errorf("Stop=%v", got)
	}
	if len(flow) != 3 {
		t.Errorf("unexpected events: %v", flow)
	}
	manifest, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "plugins", "flow", "plugin.json"))
	if err != nil || !bytes.Contains(manifest, []byte(`"name": "flow"`)) {
		t.Errorf("plugin.json: %s %v", manifest, err)
	}
	if !HookInstalled("Stop", "flow hook stop") {
		t.Error("HookInstalled(Stop) = false")
	}
	// The user's own hooks.json is never written.
	if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "hooks.json")); !os.IsNotExist(err) {
		t.Error("wrote the user's ~/.gemini/config/hooks.json")
	}

	for _, rm := range []struct {
		fn  func(string) (bool, error)
		cmd string
	}{
		{h.UninstallSessionStartHook, "flow hook session-start"},
		{h.UninstallUserPromptSubmitHook, "flow hook user-prompt-submit"},
		{h.UninstallPreToolUseHook, "flow hook pre-tool-use"},
	} {
		if removed, err := rm.fn(rm.cmd); err != nil || !removed {
			t.Fatalf("uninstall %s: %v %v", rm.cmd, removed, err)
		}
	}
	if removed, _ := h.UninstallPostToolUseHook("flow hook post-tool-use"); removed {
		t.Error("removed a PostToolUse hook that was never there")
	}
	if HookInstalled("PreInvocation", "flow hook pre-tool-use") {
		t.Error("pre-tool-use still installed")
	}
	if removed, err := h.UninstallStopHook("flow hook stop"); err != nil || !removed {
		t.Fatalf("uninstall stop: %v %v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "plugins", "flow")); !os.IsNotExist(err) {
		t.Error("plugin dir survived removing the last hook")
	}
	if removed, err := h.UninstallStopHook("flow hook stop"); err != nil || removed {
		t.Errorf("uninstall with no plugin: %v %v", removed, err)
	}
}

func TestHooksKeepForeignEntries(t *testing.T) {
	home := withHome(t)
	dir := filepath.Join(home, ".gemini", "config", "plugins", "flow")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "hooks.json"), []byte(`{"mine":{"Stop":[{"command":"./x.sh"}]}}`), 0o644)
	h := New()
	if _, err := h.InstallStopHook("flow hook stop"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UninstallStopHook("flow hook stop"); err != nil {
		t.Fatal(err)
	}
	m := readHooksFile(t, home)
	if len(m["mine"]["Stop"]) != 1 || m["flow"] != nil {
		t.Errorf("hooks after round trip: %v", m)
	}
}

const sampleTranscript = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-20T03:21:33Z","content":"<USER_REQUEST>\nfix the test\n</USER_REQUEST>"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-20T03:21:35Z","thinking":"look first","tool_calls":[{"name":"run_command","args":{"CommandLine":"go test ./..."}}]}
{"step_index":2,"source":"MODEL","type":"RUN_COMMAND","status":"DONE","created_at":"2026-11-20T03:21:40Z","content":"The command completed successfully.\nOutput:\nok"}
{"step_index":3,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":"2026-11-20T03:21:41Z","content":"checkpoint"}
{"step_index":4,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-11-20T03:21:42Z","content":"artifact bookkeeping"}
{"step_index":5,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"DONE","created_at":"2026-11-20T03:21:43Z","content":"","error":"invalid tool call"}
not json
{"step_index":6,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-20T03:21:44Z","content":"All green."}
`

func TestDecodeJSONL(t *testing.T) {
	got, err := DecodeJSONL(strings.NewReader(sampleTranscript), false)
	if err != nil {
		t.Fatal(err)
	}
	want := []harness.TranscriptEntry{
		{TS: "2026-11-20T03:21:33Z", Role: harness.RoleUser, Kind: harness.KindText, Text: "fix the test"},
		{TS: "2026-11-20T03:21:35Z", Role: harness.RoleAssistant, Kind: harness.KindThinking, Text: "look first"},
		{TS: "2026-11-20T03:21:35Z", Role: harness.RoleAssistant, Kind: harness.KindToolCall, Tool: "run_command", Text: `{"CommandLine":"go test ./..."}`},
		{TS: "2026-11-20T03:21:40Z", Role: harness.RoleTool, Kind: harness.KindToolResult, Tool: "run_command", Text: "The command completed successfully.\nOutput:\nok"},
		{TS: "2026-11-20T03:21:43Z", Role: harness.RoleTool, Kind: harness.KindToolResult, Tool: "error_message", Text: "invalid tool call", IsError: true},
		{TS: "2026-11-20T03:21:44Z", Role: harness.RoleAssistant, Kind: harness.KindText, Text: "All green."},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DecodeJSONL:\n got %+v\nwant %+v", got, want)
	}
	compact, _ := DecodeJSONL(strings.NewReader(sampleTranscript), true)
	for _, e := range compact {
		if e.Kind == harness.KindThinking || e.Kind == harness.KindToolResult {
			t.Errorf("compact kept %+v", e)
		}
	}
	if len(compact) != 3 {
		t.Errorf("compact entries=%d, want 3", len(compact))
	}
}

func TestRenderTranscriptPrefersFullLog(t *testing.T) {
	home := withHome(t)
	logs := filepath.Join(home, ".gemini", "antigravity-cli", "brain", testID, ".system_generated", "logs")
	os.MkdirAll(logs, 0o755)
	os.WriteFile(filepath.Join(logs, "transcript.jsonl"), []byte(`{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>\ntrunc"}`+"\n"), 0o644)
	var buf bytes.Buffer
	if err := New().RenderTranscript("", testID, false, &buf); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "─── User ───\ntrunc\n" {
		t.Errorf("render (compact log)=%q", got)
	}
	os.WriteFile(filepath.Join(logs, "transcript_full.jsonl"), []byte(sampleTranscript), 0o644)
	buf.Reset()
	if err := New().RenderTranscript("", testID, true, &buf); err != nil {
		t.Fatal(err)
	}
	want := "─── User ───\nfix the test\n\n─── Tool: run_command ───\n{\"CommandLine\":\"go test ./...\"}\n\n─── Assistant ───\nAll green.\n"
	if buf.String() != want {
		t.Errorf("render=%q, want %q", buf.String(), want)
	}
	if err := New().RenderTranscript("", "0796b24c-02d1-4b9f-bc25-5ea9bde779fc", false, &buf); err == nil {
		t.Error("rendered a missing transcript")
	}
	// The harness exposes the structured decoder too.
	if _, ok := New().(harness.TranscriptDecoder); !ok {
		t.Error("not a harness.TranscriptDecoder")
	}
}
