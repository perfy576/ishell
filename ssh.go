package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

func (m model) sshArgs(value session) []string {
	args := []string{"-o", "ServerAliveInterval=60", "-o", "ServerAliveCountMax=3", "-o", "FingerprintHash=sha256"}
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

	var log sshDiagnostics
	err := run("accept-new", io.MultiWriter(os.Stderr, &log))
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 255 {
		return err
	}
	change, ok := parseHostKeyChange(log.String())
	if !ok {
		return err
	}
	if !confirm(m.language(), fmt.Sprintf(m.tr("ssh_key_changed"), change.host, change.fingerprint)) {
		return nil
	}
	if err := change.replace(args); err != nil {
		return fmt.Errorf("%s%w", m.tr("ssh_key_failed"), err)
	}
	// Only retry once and require a matching key even if the file disappears.
	return run("yes", os.Stderr)
}

// Keep only startup diagnostics. A long session can write arbitrary amounts of
// data to stderr, which must still reach the terminal immediately.
type sshDiagnostics struct{ bytes.Buffer }

func (d *sshDiagnostics) Write(p []byte) (int, error) {
	d.Buffer.Write(p[:min(len(p), (16<<10)-d.Len())])
	return len(p), nil
}
