package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestSSHLeavesMenuBeforeConnecting(t *testing.T) {
	for _, protocol := range []string{"ssh", ""} {
		value := session{ID: "1", Protocol: protocol, Host: "demo", User: "deploy", Password: "test-only", InitScriptID: "init"}
		script := initScript{ID: "init", Interpreter: "bash", Content: "pwd"}
		m := newModel(nil, vaultData{Sessions: []session{value}, Scripts: []initScript{script}}, settings{})
		next, cmd := m.updateMenu(tea.KeyMsg{Type: tea.KeyEnter})
		selected := next.(model).selectedSSH
		if selected == nil || *selected != value || cmd == nil || cmd() != tea.Quit() {
			t.Fatal("selecting an SSH session must finish the menu before launching SSH")
		}
		args := m.sshArgs(value)
		if slices.Contains(args, "-p") || strings.Contains(strings.Join(args, " "), value.Password) ||
			!slices.Equal(args[len(args)-4:], []string{"-tt", "--", "deploy@demo", remoteInitCommand(script)}) {
			t.Fatalf("unexpected SSH arguments: %q", args)
		}
	}
}

func TestSSHDiagnosticsRequireChangedHostKey(t *testing.T) {
	for _, log := range []string{
		"Permission denied (publickey,password).",
		"Connection timed out",
		"Host key verification failed.",
		"WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!\nHost key verification failed.",
		"WARNING: REVOKED HOST KEY DETECTED!\nHost key verification failed.",
	} {
		if _, ok := parseHostKeyChange(log); ok {
			t.Fatalf("incorrectly classified %q", log)
		}
	}
	var d sshDiagnostics
	data := bytes.Repeat([]byte("x"), 1<<20)
	if n, err := d.Write(data); err != nil || n != len(data) || d.Len() > 16<<10 {
		t.Fatalf("diagnostic write = %d, %v, buffer = %d", n, err, d.Len())
	}
}

func testSSHSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func TestReplaceHostKeyScope(t *testing.T) {
	old, next := testSSHSigner(t).PublicKey(), testSSHSigner(t).PublicKey()
	line := func(host string, key ssh.PublicKey) string { return knownhosts.Line([]string{host}, key) + "\n" }
	host := "[demo.test]:2222"
	hash := knownhosts.HashHostname(host)
	other := "# unchanged\r\n" + line("demo.test", old) + line("[demo.test]:2223", old)
	for _, tc := range []struct {
		name, original, want string
		reject               bool
	}{
		{"exact", line(host, old), line(host, next), false},
		{"hashed", line(hash, old), line(hash, next), false},
		{"shared", line(host+",alias.test", old), line("alias.test", old) + line(host, next), false},
		{"already trusted", line(host, next), line(host, next), false},
		{"unknown", "", "", true},
		{"marked", "@cert-authority " + line(host, old), "", true},
		{"wildcard", line("[*.test]:2222", old), "", true},
		{"revoked", line(host, old) + "@revoked " + line(host, next), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "known_hosts")
			if err := os.WriteFile(path, []byte(other+tc.original), 0600); err != nil {
				t.Fatal(err)
			}
			err := replaceHostKey(path, "demo.test:2222", next)
			if (err != nil) != tc.reject {
				t.Fatalf("replaceHostKey returned %v", err)
			}
			want := tc.want
			if tc.reject {
				want = tc.original
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != other+want {
				t.Fatalf("unexpected known_hosts: %q, %v", got, err)
			}
		})
	}
}

// Exercise the system client's real error format and alias resolution. The
// server never accepts credentials, and neither SSH client reaches user auth.
func TestOpenSSHHostKeyRotation(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("OpenSSH is not installed")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	signer := testSSHSigner(t)
	cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
		t.Error("unexpected password authentication during key verification")
		return nil, errors.New("unexpected password")
	}}
	cfg.AddHostKey(signer)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			ssh.NewServerConn(conn, cfg)
			conn.Close()
		}
	}()

	path := filepath.Join(t.TempDir(), "test known_hosts")
	host := "fixture-alias"
	old := testSSHSigner(t).PublicKey()
	before := knownhosts.Line([]string{host}, old) + "\n"
	if err := os.WriteFile(path, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-F", "none", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5",
		"-o", "GlobalKnownHostsFile=none", "-o", fmt.Sprintf("UserKnownHostsFile=\"%s\"", filepath.ToSlash(path)),
		"-o", "HostKeyAlias=" + host, "-o", "HostName=127.0.0.1", "-o", "StrictHostKeyChecking=accept-new",
		"-p", fmt.Sprint(listener.Addr().(*net.TCPAddr).Port), "--", "fixture"}
	out, err := exec.Command("ssh", args...).CombinedOutput()
	change, ok := parseHostKeyChange(string(out))
	if err == nil || !ok || change.host != host || change.fingerprint != ssh.FingerprintSHA256(signer.PublicKey()) {
		t.Fatalf("expected OpenSSH host key warning, got %v: %s", err, out)
	}
	different := change
	different.fingerprint = ssh.FingerprintSHA256(old)
	if err := different.replace(args); err == nil {
		t.Fatal("accepted a key different from the displayed fingerprint")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != before {
		t.Fatal("failed verification changed the original file")
	}
	if err := change.replace(args); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != knownhosts.Line([]string{host}, signer.PublicKey())+"\n" {
		t.Fatalf("new key was not saved: %s, %v", got, err)
	}
}
