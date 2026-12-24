package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

func (m model) sshArgs(value session) []string {
	args := []string{"-o", "ServerAliveInterval=60", "-o", "ServerAliveCountMax=3"}
	script, hasScript := m.initScript(value.InitScriptID)
	if hasScript {
		args = append(args, "-tt")
	}
	if value.Port != "" && value.Port != "22" {
		args = append(args, "-p", value.Port)
	}
	target := value.Host
	if value.User != "" {
		target = value.User + "@" + target
	}
	args = append(args, "--", target)
	if hasScript {
		args = append(args, remoteInitCommand(script))
	}
	return args
}

func (m model) runSSH(value session) error {
	args := m.sshArgs(value)
	env := os.Environ()
	if value.Password != "" {
		executable, err := os.Executable()
		if err != nil {
			return fmt.Errorf("find ishell executable: %w", err)
		}
		server, err := startAskpassServer(sessionSecrets{Password: value.Password})
		if err != nil {
			return fmt.Errorf("start password helper: %w", err)
		}
		defer server.Close()
		env = append(env,
			"SSH_ASKPASS="+executable,
			"SSH_ASKPASS_REQUIRE=force",
			"DISPLAY=ishell:0",
			askpassAddressEnv+"="+server.listener.Addr().String(),
			askpassTokenEnv+"="+server.token,
		)
	}

	run := func(checking string, stderr io.Writer) error {
		resetSSHInput()
		cmd := exec.Command("ssh", append([]string{"-o", "StrictHostKeyChecking=" + checking}, args...)...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.Env = os.Stdin, os.Stdout, stderr, env
		return cmd.Run()
	}

	return run("accept-new", os.Stderr)
}
