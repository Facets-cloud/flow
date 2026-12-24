package opencode

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"flow/internal/harness"
)

func TestModelReachesEveryLaunchShape(t *testing.T) {
	o := &opencode{}
	opts := harness.LaunchOpts{Model: "opencode-go/deepseek-v4.1-flash", Effort: "high", SkipPermissions: true}

	want := []string{"opencode", "run", "--standalone", "--auto", "--session", "ses_a", "-m", "opencode-go/deepseek-v4.1-flash#high", "do it"}
	if got := o.AutoRunArgv("ses_a", "do it", opts); !reflect.DeepEqual(got, want) {
		t.Errorf("AutoRunArgv = %q, want %q", got, want)
	}

	defer func(orig func(...string) ([]byte, error)) { APIRunner = orig }(APIRunner)
	var body struct {
		Model map[string]string `json:"model"`
	}
	APIRunner = func(args ...string) ([]byte, error) { return nil, json.Unmarshal([]byte(args[2]), &body) }
	if _, err := o.NewSessionID("/tmp", opts); err != nil {
		t.Fatalf("NewSessionID: %v", err)
	}
	ref := map[string]string{"providerID": "opencode-go", "id": "deepseek-v4.1-flash", "variant": "high"}
	if !reflect.DeepEqual(body.Model, ref) {
		t.Errorf("session.create model = %v, want %v", body.Model, ref)
	}

	if got := o.ResumeCmd("ses_a", opts); !strings.Contains(got, "/api/session/ses_a/model") || !strings.Contains(got, "deepseek-v4.1-flash") {
		t.Errorf("ResumeCmd does not select the model: %s", got)
	}

	defer func(orig func(string) (string, error)) { WriteScript = orig }(WriteScript)
	var script string
	WriteScript = func(s string) (string, error) { script = s; return "/tmp/x", nil }
	o.LaunchCmd("ses_a", "do it", opts)
	model, prompt := strings.Index(script, "/api/session/ses_a/model"), strings.Index(script, "/api/session/ses_a/prompt")
	if model < 0 || prompt < 0 || model > prompt {
		t.Errorf("launch script must select the model before the prompt:\n%s", script)
	}
}

func TestInvalidModelIsRejected(t *testing.T) {
	o := &opencode{}
	defer func(orig func(...string) ([]byte, error)) { APIRunner = orig }(APIRunner)
	APIRunner = func(...string) ([]byte, error) { t.Fatal("session created with an invalid model"); return nil, nil }
	for _, opts := range []harness.LaunchOpts{{Model: "deepseek"}, {Model: "/x"}, {Effort: "high"}} {
		if _, err := o.NewSessionID("/tmp", opts); err == nil {
			t.Errorf("NewSessionID(%+v) accepted an unusable model choice", opts)
		}
	}
}
