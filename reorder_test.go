package main

import (
	"context"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestShiftArrowReordersVisibleSiblings(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode rootMode
		data vaultData
	}{
		{"groups", shellMode, vaultData{Groups: []group{{ID: "a"}, {ID: "hidden", ParentID: "a"}, {ID: "b"}, {ID: "c"}}}},
		{"sessions", shellMode, vaultData{Sessions: []session{{ID: "a"}, {ID: "hidden", GroupID: "other"}, {ID: "b"}, {ID: "c"}}}},
		{"command groups", commandMode, vaultData{CommandGroups: []commandGroup{{ID: "a"}, {ID: "hidden", ParentID: "a"}, {ID: "b"}, {ID: "c"}}}},
		{"commands", commandMode, vaultData{Commands: []quickCommand{{ID: "a"}, {ID: "hidden", GroupID: "other"}, {ID: "b"}, {ID: "c"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json")}
			if err := s.initialize(nil); err != nil {
				t.Fatal(err)
			}
			m := newModel(s, tc.data, settings{})
			m.mode = tc.mode
			for _, step := range []struct {
				key    tea.KeyType
				want   string
				cursor int
			}{
				{tea.KeyShiftDown, "bac", 1},
				{tea.KeyShiftDown, "bca", 2},
				{tea.KeyShiftDown, "bca", 2},
				{tea.KeyShiftUp, "bac", 1},
				{tea.KeyShiftUp, "abc", 0},
				{tea.KeyShiftUp, "abc", 0},
			} {
				next, _ := m.Update(tea.KeyMsg{Type: step.key})
				m = next.(model)
				rows := m.rows()
				if order := rows[0].id + rows[1].id + rows[2].id; order != step.want || m.cursor != step.cursor {
					t.Fatalf("after %v order=%q cursor=%d, want %q cursor=%d", step.key, order, m.cursor, step.want, step.cursor)
				}
				saved, err := s.unlock(nil)
				if err != nil || !reflect.DeepEqual(saved, m.data) {
					t.Fatalf("saved order differs from menu after %v: %v", step.key, err)
				}
			}
		})
	}
}

func TestReorderANSIShiftArrows(t *testing.T) {
	dir := t.TempDir()
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json")}
	if err := s.initialize(nil); err != nil {
		t.Fatal(err)
	}
	data := vaultData{Sessions: []session{
		{ID: "a", GroupID: "sub"}, {ID: "hidden"}, {ID: "b", GroupID: "sub"}, {ID: "c", GroupID: "sub"},
	}}
	m := newModel(s, data, settings{})
	m.groupStack = []string{"sub"}
	// Standard terminal sequences for Shift+Down twice, Shift+Up, then Ctrl+C.
	keys := strings.NewReader("\x1b[1;2B\x1b[1;2B\x1b[1;2A\x03")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(keys), tea.WithOutput(io.Discard),
		tea.WithoutRenderer(), tea.WithoutSignalHandler()).Run()
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.unlock(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Sessions) != 4 || saved.Sessions[0].ID != "b" || saved.Sessions[1].ID != "hidden" ||
		saved.Sessions[2].ID != "a" || saved.Sessions[3].ID != "c" {
		t.Fatalf("unexpected stored order after ANSI input: %+v", saved.Sessions)
	}
}

func TestReorderBoundariesAndSaveFailure(t *testing.T) {
	m := newModel(&store{}, vaultData{
		Groups:   []group{{ID: "group"}},
		Sessions: []session{{ID: "a"}, {ID: "b"}},
	}, settings{Language: "en"})
	for _, index := range []int{0, 2, 3} {
		m.cursor = index
		next, _ := m.updateMenu(tea.KeyMsg{Type: tea.KeyShiftDown})
		m = next.(model)
		if m.cursor != index || m.message != "" {
			t.Fatalf("unexpected move across menu boundary at %d", index)
		}
	}
	m.cursor = 1
	next, _ := m.updateMenu(tea.KeyMsg{Type: tea.KeyShiftDown})
	m = next.(model)
	if m.message == "" || m.cursor != 1 || m.rows()[1].id != "a" {
		t.Fatal("failed save should report the error and keep the original selection and order")
	}
}
