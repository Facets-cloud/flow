package opencode

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"flow/internal/harness"
)

func TestNewSessionID(t *testing.T) {
	defer func(orig func(...string) ([]byte, error)) { APIRunner = orig }(APIRunner)
	APIRunner = func(args ...string) ([]byte, error) {
		if len(args) != 3 || args[0] != "session.create" || args[1] != "-d" {
			t.Fatalf("unexpected API args: %v", args)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(args[2]), &body); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		if body["location"].(map[string]any)["directory"] != "/tmp/task" {
			t.Errorf("unexpected location: %v", body["location"])
		}
		return []byte(`{"data":{"id":"` + body["id"].(string) + `"}}`), nil
	}
	id, err := New().NewSessionID("/tmp/task", harness.LaunchOpts{})
	if err != nil {
		t.Fatalf("NewSessionID: %v", err)
	}
	if !sessionIDRe.MatchString(id) || len(id) != 30 {
		t.Errorf("invalid session id %q", id)
	}
}

func TestValidateSessionID(t *testing.T) {
	valid := []string{
		"ses_f306b15a4ffe4Wz02a3xyjpwmN",
		"ses_abc123",
	}
	for _, id := range valid {
		if err := New().ValidateSessionID(id); err != nil {
			t.Errorf("expected %q valid, got %v", id, err)
		}
	}
	invalid := []string{
		"",
		"f306b15a4ffe4Wz02a3xyjpwmN",
		"550e8400-e29b-41d4-a716-446655440000",
		"ses_",
		"ses_has-dash",
	}
	for _, id := range invalid {
		if err := New().ValidateSessionID(id); err == nil {
			t.Errorf("expected %q rejected", id)
		}
	}
}

func TestLiveSessionIDs(t *testing.T) {
	defer func(orig func() ([]byte, error)) { PSRunner = orig }(PSRunner)
	PSRunner = func() ([]byte, error) {
		return []byte(`123 opencode --session ses_Aaa111
124 opencode -s ses_bbb222 --prompt x
125 opencode --session=ses_ccc333
126 opencode api post /api/session/ses_ddd444/prompt --data '{}'
127 opencode run --auto --session ses_eee555 "explain opencode --session ses_fff666"
128 opencode api post /api/session/ses_ggg777/prompt --data '{"text":"mention /api/session/ses_hhh888/prompt"}'
129 claude --session-id 550e8400-e29b-41d4-a716-446655440000
130 opencode
`), nil
	}
	live, err := New().LiveSessionIDs()
	if err != nil {
		t.Fatalf("LiveSessionIDs: %v", err)
	}
	for _, id := range []string{"ses_aaa111", "ses_bbb222", "ses_ccc333", "ses_ddd444", "ses_eee555", "ses_ggg777"} {
		if live[id] != 1 {
			t.Errorf("expected 1 live process for %s, got %d", id, live[id])
		}
	}
	for _, id := range []string{"ses_fff666", "ses_hhh888"} {
		if live[id] != 0 {
			t.Errorf("prompt-mentioned id %s should not be live", id)
		}
	}
	if len(live) != 6 {
		t.Errorf("expected 6 ids, got %v", live)
	}
}

func TestLaunchCmdScriptedInjection(t *testing.T) {
	var written string
	defer func(orig func(string) (string, error)) { WriteScript = orig }(WriteScript)
	WriteScript = func(body string) (string, error) {
		written = body
		return "/tmp/flow-oc-launch-test.sh", nil
	}

	got := New().LaunchCmd("ses_abc123", "bootstrap prompt", harness.LaunchOpts{})
	if got != "bash '/tmp/flow-oc-launch-test.sh'" {
		t.Errorf("expected short script invocation, got %q", got)
	}
	for _, want := range []string{"ses_abc123", "/api/session/ses_abc123/prompt", "bootstrap prompt", "exec opencode"} {
		if !strings.Contains(written, want) {
			t.Errorf("script missing %q; got:\n%s", want, written)
		}
	}

	got = New().ResumeCmd("ses_abc123", harness.LaunchOpts{})
	if got != "opencode --session ses_abc123" {
		t.Errorf("resume without inject should stay a plain command, got %q", got)
	}
}

func TestLaunchCmdScriptCreationFailureDoesNotLaunch(t *testing.T) {
	defer func(orig func(string) (string, error)) { WriteScript = orig }(WriteScript)
	WriteScript = func(string) (string, error) {
		return "", errors.New("disk full")
	}
	launch := New().LaunchCmd("ses_abc123", "bootstrap prompt", harness.LaunchOpts{})
	binDir := t.TempDir()
	fakeOpenCode := "#!/bin/sh\necho opencode invoked\n"
	if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte(fakeOpenCode), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", launch)
	cmd.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected launch script creation failure")
	}
	if !strings.Contains(string(output), "flow: could not create launch script") {
		t.Fatalf("missing launch script error: %s", output)
	}
	if strings.Contains(string(output), "opencode") {
		t.Fatalf("unexpected OpenCode launch: %s", output)
	}
}

func TestLaunchCmdPromptInjectionFailureCleansPayload(t *testing.T) {
	defer func(orig func(string) (string, error)) { WriteScript = orig }(WriteScript)
	WriteScript = writeScript
	launch := New().LaunchCmd("ses_abc123", "bootstrap prompt", harness.LaunchOpts{})
	binDir := t.TempDir()
	payloadDir := t.TempDir()
	fakeOpenCode := "#!/bin/sh\nexit 42\n"
	if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte(fakeOpenCode), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeMktemp := "#!/bin/sh\ncommand -p mktemp \"$FLOW_TEST_PAYLOAD_DIR/flow-oc-inject.XXXXXX\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "mktemp"), []byte(fakeMktemp), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", launch)
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FLOW_TEST_PAYLOAD_DIR="+payloadDir,
	)
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected prompt injection failure")
	}
	if !strings.Contains(string(output), "flow: prompt injection failed") {
		t.Errorf("missing prompt injection error: %s", output)
	}
	after, globErr := filepath.Glob(filepath.Join(payloadDir, "flow-oc-inject.*"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	for _, path := range after {
		_ = os.Remove(path)
		t.Errorf("payload left behind after failed injection: %s", path)
	}
}

func TestLaunchCmdSupportsScriptPathWithSpaces(t *testing.T) {
	tmpDir := filepath.Join(t.TempDir(), "tmp with spaces")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmpDir)
	defer func(orig func(string) (string, error)) { WriteScript = orig }(WriteScript)
	WriteScript = writeScript
	launch := New().LaunchCmd("ses_abc123", "bootstrap prompt", harness.LaunchOpts{})
	binDir := t.TempDir()
	fakeOpenCode := "#!/bin/sh\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte(fakeOpenCode), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", launch)
	cmd.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launch with spaced script path failed: %v\n%s", err, output)
	}
}

func TestRenderExportV2(t *testing.T) {
	data := `{"info":{"id":"ses_v2"},"messages":[
		{"type":"user","text":"hello v2"},
		{"type":"assistant","content":[{"type":"reasoning","text":"thinking v2"},{"type":"text","text":"hi v2"}]}
	]}`
	var out strings.Builder
	if err := RenderExport([]byte(data), false, &out); err != nil {
		t.Fatalf("RenderExport v2: %v", err)
	}
	for _, want := range []string{"─── User ───", "hello v2", "─── Assistant ───", "hi v2", "─── Reasoning ───"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("v2 render missing %q; got:\n%s", want, out.String())
		}
	}
}

type failAfterWriter struct {
	remaining int
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.remaining == 0 {
		return 0, errors.New("write failed")
	}
	w.remaining--
	return len(p), nil
}

func TestRenderExportReturnsWriteErrors(t *testing.T) {
	data := `{"info":{"id":"ses_x"},"messages":[
		{"info":{"role":"user"},"parts":[{"type":"text","text":"hello"}]},
		{"info":{"role":"assistant"},"parts":[
			{"type":"reasoning","text":"thinking"},
			{"type":"tool","tool":"bash","state":{"status":"completed","title":"ls","output":"file.go"}}
		]}
	]}`
	for writes := 0; writes < 10; writes++ {
		w := &failAfterWriter{remaining: writes}
		if err := RenderExport([]byte(data), false, w); err == nil {
			t.Fatalf("expected write %d to fail", writes+1)
		}
	}
}

func TestTruncatePreservesUTF8Boundary(t *testing.T) {
	got := truncate(strings.Repeat("界", 167), 500)
	if !utf8.ValidString(got) {
		t.Fatal("truncated text is not valid UTF-8")
	}
	want := strings.Repeat("界", 166) + "…"
	if got != want {
		t.Fatalf("unexpected truncation: got %q, want %q", got, want)
	}
}

func TestRenderExport(t *testing.T) {
	data := `{"info":{"id":"ses_x"},"messages":[
		{"info":{"role":"user"},"parts":[{"type":"text","text":"hello"}]},
		{"info":{"role":"assistant"},"parts":[
			{"type":"reasoning","text":"thinking..."},
			{"type":"text","text":"hi there"},
			{"type":"tool","tool":"bash","state":{"status":"completed","title":"ls","output":"file.go"}}
		]}
	]}`

	var full strings.Builder
	if err := RenderExport([]byte(data), false, &full); err != nil {
		t.Fatalf("RenderExport: %v", err)
	}
	for _, want := range []string{"─── User ───", "hello", "─── Assistant ───", "hi there", "─── Reasoning ───", "─── Tool: bash ───", "file.go"} {
		if !strings.Contains(full.String(), want) {
			t.Errorf("full render missing %q; got:\n%s", want, full.String())
		}
	}

	var compact strings.Builder
	if err := RenderExport([]byte(data), true, &compact); err != nil {
		t.Fatalf("RenderExport compact: %v", err)
	}
	if strings.Contains(compact.String(), "Reasoning") || strings.Contains(compact.String(), "file.go") {
		t.Errorf("compact render should omit reasoning and tool output; got:\n%s", compact.String())
	}
	if !strings.Contains(compact.String(), "─── Tool: bash ───") {
		t.Errorf("compact render should keep tool headers; got:\n%s", compact.String())
	}
}
