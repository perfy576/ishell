package main

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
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
