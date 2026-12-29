package harness

import (
	"os"
	"os/exec"
)

// ChildEnv returns the environment for a background session flow starts. The
// app package replaces it with its session-variable filter, which needs the
// full harness registry and so cannot live here.
var ChildEnv = os.Environ

// UseChildEnv gives cmd the ChildEnv environment. Call it after setting
// cmd.Dir: os/exec only points PWD at Dir when Env is nil.
func UseChildEnv(cmd *exec.Cmd) {
	cmd.Env = ChildEnv()
	if cmd.Dir != "" {
		cmd.Env = append(cmd.Env, "PWD="+cmd.Dir)
	}
}
