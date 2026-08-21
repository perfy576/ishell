package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestVaultEncryptionRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	salt := bytes.Repeat([]byte{2}, 16)
	file, err := encrypt(key, salt, true, []byte(`{"groups":[{"name":"production"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if file.Ciphertext == `{"groups":[{"name":"production"}]}` {
		t.Fatal("vault was not encrypted")
	}
	plain, err := decrypt(key, file)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != `{"groups":[{"name":"production"}]}` {
		t.Fatalf("unexpected plaintext: %s", plain)
	}
	if _, err := decrypt(bytes.Repeat([]byte{3}, 32), file); err == nil {
		t.Fatal("wrong key decrypted vault")
	}
}

func TestLanguageFromLocaleUsesSupportedPrimaryLanguage(t *testing.T) {
	for _, value := range []struct {
		locale string
		want   string
	}{
		{locale: "zh-CN", want: "zh"},
		{locale: "zh_TW.UTF-8", want: "zh"},
		{locale: "en-US", want: "en"},
		{locale: "en_GB.UTF-8", want: "en"},
		{locale: "ja-JP", want: ""},
	} {
		if got := languageFromLocale(value.locale); got != value.want {
			t.Fatalf("languageFromLocale(%q) = %q, want %q", value.locale, got, value.want)
		}
	}
}

func TestConfirmationPromptUsesCurrentLanguage(t *testing.T) {
	englishAction := translate("en", "clear_locked_vault")
	if got := confirmationPrompt("en", englishAction); got != englishAction+"? [y/N] " {
		t.Fatalf("English confirmation prompt = %q", got)
	}
	chineseAction := translate("zh", "clear_locked_vault")
	if got := confirmationPrompt("zh", chineseAction); got != chineseAction+"？[y/N] " {
		t.Fatalf("Chinese confirmation prompt = %q", got)
	}
	if got := translate("zh", "cancelled"); got != "已取消。" {
		t.Fatalf("Chinese cancellation = %q", got)
	}
}

func TestChangeVaultPasswordReencryptsData(t *testing.T) {
	dir := t.TempDir()
	oldPassword := []byte("old-password")
	salt := bytes.Repeat([]byte{2}, 16)
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), key: deriveKey(oldPassword, salt), salt: salt, password: true}
	want := vaultData{Sessions: []session{{ID: "session", Name: "Production"}}}
	if err := s.save(want); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(s.vaultPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.changeVaultPassword([]byte("wrong-password"), []byte("new-password")); err == nil {
		t.Fatal("wrong current password changed the vault")
	}
	afterFailedChange, err := os.ReadFile(s.vaultPath)
	if err != nil || !bytes.Equal(before, afterFailedChange) {
		t.Fatalf("failed password change modified vault: %v", err)
	}
	if err := s.changeVaultPassword(oldPassword, []byte("new-password")); err != nil {
		t.Fatal(err)
	}
	reader := &store{vaultPath: s.vaultPath}
	restored, err := reader.unlock([]byte("new-password"))
	if err != nil || len(restored.Sessions) != 1 || restored.Sessions[0].ID != "session" {
		t.Fatalf("new password did not unlock data: %#v, %v", restored, err)
	}
	if _, err := (&store{vaultPath: s.vaultPath}).unlock(oldPassword); err == nil {
		t.Fatal("old password unlocked the re-encrypted vault")
	}
}

func TestNoPasswordVaultUsesLocalKey(t *testing.T) {
	dir := t.TempDir()
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), settingsPath: filepath.Join(dir, "settings.json")}
	if err := s.initialize(nil); err != nil {
		t.Fatal(err)
	}
	want := vaultData{Sessions: []session{{ID: "local-key", Name: "Local key session"}}}
	if err := s.save(want); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "vault.key")); err != nil {
		t.Fatalf("local vault key was not created: %v", err)
	}

	reader := &store{dir: dir, vaultPath: s.vaultPath, settingsPath: s.settingsPath}
	restored, err := reader.unlock(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Sessions) != 1 || restored.Sessions[0].ID != want.Sessions[0].ID {
		t.Fatalf("local key did not unlock vault: %#v", restored)
	}
}

func TestChangeVaultPasswordMaintainsLocalKey(t *testing.T) {
	dir := t.TempDir()
	password := []byte("vault-password")
	salt := bytes.Repeat([]byte{4}, 16)
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), settingsPath: filepath.Join(dir, "settings.json"), key: deriveKey(password, salt), salt: salt, password: true}
	want := vaultData{Sessions: []session{{ID: "password-change", Name: "Password change session"}}}
	if err := s.save(want); err != nil {
		t.Fatal(err)
	}
	if err := s.changeVaultPassword(password, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "vault.key")); err != nil {
		t.Fatalf("local vault key was not created: %v", err)
	}
	reader := &store{dir: dir, vaultPath: s.vaultPath, settingsPath: s.settingsPath}
	if restored, err := reader.unlock(nil); err != nil || len(restored.Sessions) != 1 || restored.Sessions[0].ID != want.Sessions[0].ID {
		t.Fatalf("no-password vault did not unlock with local key: %#v, %v", restored, err)
	}
	if err := s.changeVaultPassword(nil, []byte("new-password")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "vault.key")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("local vault key remained after setting a password: %v", err)
	}
	if restored, err := (&store{vaultPath: s.vaultPath}).unlock([]byte("new-password")); err != nil || len(restored.Sessions) != 1 || restored.Sessions[0].ID != want.Sessions[0].ID {
		t.Fatalf("password-protected vault did not unlock: %#v, %v", restored, err)
	}
}

func TestClearDataPreservesInstalledExecutable(t *testing.T) {
	dir := t.TempDir()
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), settingsPath: filepath.Join(dir, "settings.json"), keyPath: filepath.Join(dir, "vault.key")}
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(bin, "ishell.exe")
	if err := os.WriteFile(installed, []byte("installed executable"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vault.json", "settings.json", "vault.key", "backup.zip"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "old-backups"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.clearData(); err != nil {
		t.Fatal(err)
	}
	if contents, err := os.ReadFile(installed); err != nil || string(contents) != "installed executable" {
		t.Fatalf("installed executable was not preserved: %q, %v", contents, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "bin" {
		t.Fatalf("remaining data directory entries = %#v", entries)
	}
}

func TestClearDataRejectsInconsistentPaths(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "keep-me")
	if err := os.WriteFile(marker, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "unexpected.json"), settingsPath: filepath.Join(dir, "settings.json")}
	if err := s.clearData(); err == nil {
		t.Fatal("clearData accepted inconsistent paths")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("clearData removed data after rejecting paths: %v", err)
	}
}

func TestStoredLanguageUsesOnlyValidSavedLanguage(t *testing.T) {
	dir := t.TempDir()
	s := &store{settingsPath: filepath.Join(dir, "settings.json")}
	if err := os.WriteFile(s.settingsPath, []byte(`{"language":"zh"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := s.storedLanguage(); got != "zh" {
		t.Fatalf("storedLanguage = %q, want zh", got)
	}
	if err := os.WriteFile(s.settingsPath, []byte(`{"language":"unsupported"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := s.storedLanguage(); got != "" {
		t.Fatalf("storedLanguage accepted unsupported language %q", got)
	}
}

func TestDeleteLastRunePreservesUTF8(t *testing.T) {
	value := "Command 名称中"
	for _, want := range []string{"Command 名称", "Command 名", "Command ", "Command"} {
		value = deleteLastRune(value)
		if value != want {
			t.Fatalf("deleteLastRune = %q, want %q", value, want)
		}
	}
}

func TestPruneBackupsKeepsMostRecentDirectories(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"ishell-20260101-000000", "ishell-20260102-000000", "ishell-20260103-000000", "not-ishell", "ishell-not-a-date"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneBackups(root, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "ishell-20260101-000000")); !os.IsNotExist(err) {
		t.Fatal("old backup was not removed")
	}
	for _, name := range []string{"ishell-20260102-000000", "ishell-20260103-000000", "not-ishell", "ishell-not-a-date"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatalf("%s should remain: %v", name, err)
		}
	}
}

func TestReadSettingsNormalizesNullBackupDirectory(t *testing.T) {
	dir := t.TempDir()
	s := &store{settingsPath: filepath.Join(dir, "settings.json")}
	if err := os.WriteFile(s.settingsPath, []byte(`{"backup_dir":"\u0000\u0000","backup_hours":0,"backup_max":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	value, err := s.readSettings()
	if err != nil || value.BackupDir != "" {
		t.Fatalf("normalized settings = %#v, %v", value, err)
	}
	contents, err := os.ReadFile(s.settingsPath)
	if err != nil || strings.Contains(string(contents), `\u0000`) {
		t.Fatalf("normalized settings were not persisted: %q, %v", contents, err)
	}
}

func TestBackupSettingsNormalizeNullCharacters(t *testing.T) {
	dir := t.TempDir()
	m := newModel(&store{settingsPath: filepath.Join(dir, "settings.json")}, vaultData{}, settings{})
	if err := m.saveBackupSettingsValues([]string{"\x00", "\x000", "\x000", "", "", ""}); err != nil {
		t.Fatal(err)
	}
	if m.settings.BackupDir != "" || m.settings.BackupHours != 0 || m.settings.BackupMax != 0 {
		t.Fatalf("normalized backup settings = %#v", m.settings)
	}
}

func TestTelnetLoginStateFillsUserAndPasswordOnce(t *testing.T) {
	state := telnetLoginState{user: "admin", password: "secret"}
	if reply := state.observe("login:"); len(reply) != 1 || reply[0] != "admin\r\n" {
		t.Fatalf("unexpected login reply: %#v", reply)
	}
	if reply := state.observe("Password:"); len(reply) != 1 || reply[0] != "secret\r\n" {
		t.Fatalf("unexpected password reply: %#v", reply)
	}
	if reply := state.observe("Password:"); reply != nil {
		t.Fatalf("password was sent twice: %#v", reply)
	}
}

func TestTelnetLoginStateSendsInitScriptAfterPassword(t *testing.T) {
	state := telnetLoginState{user: "admin", password: "secret", script: "cd /srv\nprintf ready"}
	state.observe("login:")
	replies := state.observe("password:")
	if len(replies) != 2 || replies[0] != "secret\r\n" || replies[1] != "cd /srv\r\nprintf ready\r\n" {
		t.Fatalf("unexpected Telnet initialization: %#v", replies)
	}
}

func TestRemoteInitCommandKeepsScriptOutOfShellSyntax(t *testing.T) {
	command := remoteInitCommand(initScript{Interpreter: "bash", Content: "cd '/srv/app'\necho $HOME"})
	if !strings.HasPrefix(command, "bash -lc '") || !strings.Contains(command, "Y2QgJy9zcnYvYXBwJwplY2hvICRIT01F") || !strings.Contains(command, "exec bash -i") {
		t.Fatalf("unexpected remote command: %q", command)
	}
}

func TestSessionScriptSelectionUsesExplicitSaveAndCancel(t *testing.T) {
	newSessionForm := func(directory string) (model, *store) {
		vaultPassword := []byte("vault-password")
		salt := bytes.Repeat([]byte{1}, 16)
		store := &store{dir: directory, vaultPath: filepath.Join(directory, "vault.json"), key: deriveKey(vaultPassword, salt), salt: salt, password: true}
		model := newModel(store, vaultData{Scripts: []initScript{{ID: "script", Name: "Setup", Interpreter: "sh", Content: "cd /srv"}}}, settings{Language: "en"})
		model.screen, model.formField = sessionFormScreen, 6
		model.formValues = []string{"Production", "ssh", "example.test", "deploy", "22", "", ""}
		return model, store
	}

	cancelledForm, _ := newSessionForm(t.TempDir())
	updated, _ := cancelledForm.updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	picker := updated.(model)
	picker.cursor = 2
	updated, _ = picker.updateScriptPicker(tea.KeyMsg{Type: tea.KeyEnter})
	draft := updated.(model)
	if draft.formField != len(draft.formValues) || draft.formValues[6] != "script" {
		t.Fatalf("selected script should focus the explicit save action: %#v", draft)
	}
	if view := draft.formView(); !strings.Contains(view, "[Save]") || !strings.Contains(view, "[Cancel]") {
		t.Fatalf("session form actions missing from view: %q", view)
	}
	updated, _ = draft.updateForm(tea.KeyMsg{Type: tea.KeyEsc})
	if result := updated.(model); result.screen != menuScreen || len(result.data.Sessions) != 0 {
		t.Fatalf("Esc should cancel the selected script draft: %#v", result)
	}

	savedForm, savedStore := newSessionForm(t.TempDir())
	updated, _ = savedForm.updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	picker = updated.(model)
	picker.cursor = 2
	updated, _ = picker.updateScriptPicker(tea.KeyMsg{Type: tea.KeyEnter})
	updated, _ = updated.(model).updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	result := updated.(model)
	if result.screen != menuScreen || len(result.data.Sessions) != 1 || result.data.Sessions[0].InitScriptID != "script" {
		t.Fatalf("explicit save did not persist the selected script: %#v", result)
	}
	stored, err := savedStore.unlock([]byte("vault-password"))
	if err != nil || len(stored.Sessions) != 1 || stored.Sessions[0].InitScriptID != "script" {
		t.Fatalf("saved session did not persist to the vault: %v", err)
	}
}

func TestMutationFormsExposePrimaryAndCancelActions(t *testing.T) {
	cases := []struct {
		screen  screen
		values  []string
		primary string
	}{
		{sessionFormScreen, []string{"", "ssh", "", "", "22", "", ""}, "Save"},
		{groupFormScreen, []string{""}, "Save"},
		{commandFormScreen, []string{"", ""}, "Save"},
		{commandGroupFormScreen, []string{""}, "Save"},
		{backupSettingsScreen, []string{"", "0", "0", "", "Disabled", ""}, "Save"},
		{backupLabelScreen, []string{""}, "Back up"},
		{webDAVSettingsScreen, []string{"disabled", "", "", "", "", "Test configuration", "Cloud backups"}, "Save"},
		{languageSettingsScreen, []string{"auto"}, "Save"},
		{changeVaultPasswordScreen, []string{"", "", ""}, "Save"},
		{restorePasswordScreen, []string{""}, "Restore"},
		{scriptFormScreen, []string{"", "sh", ""}, "Save"},
	}
	for _, value := range cases {
		m := newModel(nil, vaultData{}, settings{Language: "en"})
		m.screen, m.formValues = value.screen, value.values
		view := m.formView()
		if !strings.Contains(view, "["+value.primary+"]") || !strings.Contains(view, "[Cancel]") {
			t.Fatalf("screen %d actions missing from view: %q", value.screen, view)
		}
	}
}

func TestBackupPasswordsDisplayInPlainText(t *testing.T) {
	const password = "backup-password"
	backupSettings := newModel(nil, vaultData{}, settings{Language: "en"})
	backupSettings.screen = backupSettingsScreen
	backupSettings.formValues = []string{"", "0", "0", password, "", ""}
	restoreBackup := newModel(nil, vaultData{}, settings{Language: "en"})
	restoreBackup.screen, restoreBackup.formValues = restorePasswordScreen, []string{password}

	for _, form := range []model{backupSettings, restoreBackup} {
		if view := form.formView(); !strings.Contains(view, password) {
			t.Fatalf("backup password should be visible: %q", view)
		}
	}

	legacyVault := restoreBackup
	legacyVault.restoreLegacyPassword = true
	if view := legacyVault.formView(); strings.Contains(view, password) {
		t.Fatalf("legacy vault password should remain masked: %q", view)
	}
}

func TestRowsKeepSavedManualOrder(t *testing.T) {
	model := newModel(nil, vaultData{
		Groups:   []group{{ID: "second", Name: "Second"}, {ID: "first", Name: "First"}},
		Sessions: []session{{ID: "b", Name: "B"}, {ID: "a", Name: "A"}},
	}, settings{})
	rows := model.rows()
	got := []string{rows[0].id, rows[1].id, rows[2].id, rows[3].id}
	want := []string{"second", "first", "b", "a"}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("manual order changed: got %v, want %v", got, want)
		}
	}
}

func TestNameInUseCoversGroupsAndSessions(t *testing.T) {
	model := newModel(nil, vaultData{Groups: []group{{ID: "group", Name: "Shared"}}, Sessions: []session{{ID: "session", Name: "Connection"}}}, settings{})
	if !model.nameInUse("", "shared", "") || !model.nameInUse("", "CONNECTION", "") {
		t.Fatal("same-level names should be case-insensitively unique")
	}
	if model.nameInUse("", "Shared", "group") || model.nameInUse("", "Connection", "session") {
		t.Fatal("editing an item should ignore its own name")
	}
}

func TestQuickCommandModeKeepsSavedOrderAndSwitchesAtRoot(t *testing.T) {
	m := newModel(nil, vaultData{
		CommandGroups: []commandGroup{{ID: "second", Name: "Second"}, {ID: "first", Name: "First"}},
		Commands:      []quickCommand{{ID: "b", Name: "B", Command: "echo b", Platform: runtime.GOOS}, {ID: "a", Name: "A", Command: "echo a", Platform: runtime.GOOS}},
	}, settings{})
	m.mode = commandMode
	rows := m.rows()
	got := []string{rows[0].id, rows[1].id, rows[2].id, rows[3].id}
	want := []string{"second", "first", "b", "a"}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("quick command order changed: got %v, want %v", got, want)
		}
	}

	updated, _ := m.updateMenu(tea.KeyMsg{Type: tea.KeyLeft})
	if updated.(model).mode != shellMode {
		t.Fatal("left arrow should select Shell at the root")
	}
	updated, _ = updated.(model).updateMenu(tea.KeyMsg{Type: tea.KeyRight})
	if updated.(model).mode != commandMode {
		t.Fatal("right arrow should select Quick Commands at the root")
	}
}

func TestMigrateLegacyCommandPlatforms(t *testing.T) {
	data := vaultData{Commands: []quickCommand{{ID: "legacy", Command: "echo legacy"}, {ID: "tagged", Command: "echo tagged", Platform: "linux"}}}
	if !migrateLegacyCommandPlatforms(&data) {
		t.Fatal("legacy command should be migrated")
	}
	if data.Commands[0].Platform != runtime.GOOS || data.Commands[1].Platform != "linux" {
		t.Fatalf("unexpected platform migration: %#v", data.Commands)
	}
	if migrateLegacyCommandPlatforms(&data) {
		t.Fatal("migrated commands should not be changed again")
	}
}

func TestInstalledExecutablePathUsesUserLocalBin(t *testing.T) {
	if runtime.GOOS != "windows" {
		return
	}
	path, err := installedExecutablePath()
	if err != nil {
		t.Fatal(err)
	}
	wantSuffix := filepath.Join(".ishell", "bin", "ishell.exe")
	if !strings.HasSuffix(path, wantSuffix) {
		t.Fatalf("installed executable path = %q, want suffix %q", path, wantSuffix)
	}
}

func TestMenuHeaderShowsVersionAndAvoidsDuplicateRootTitle(t *testing.T) {
	m := newModel(nil, vaultData{}, settings{Language: "en"})
	m.mode = commandMode
	view := m.View()
	if !strings.Contains(view, "iShell v"+appVersion) || !strings.Contains(view, "[Quick Commands]") {
		t.Fatalf("unexpected menu header: %q", view)
	}
	if strings.Contains(view, "[Quick Commands]\nQuick Commands") {
		t.Fatalf("root title should not duplicate the active tab: %q", view)
	}
}

func TestQuickCommandHeaderHasChineseTranslations(t *testing.T) {
	if got, want := translate("zh", "shell"), "终端会话"; got != want {
		t.Fatalf("shell translation = %q, want %q", got, want)
	}
	if got, want := translate("zh", "quick_commands"), "快捷命令"; got != want {
		t.Fatalf("quick command translation = %q, want %q", got, want)
	}
}

func TestVersionComparison(t *testing.T) {
	for _, test := range []struct {
		candidate string
		current   string
		want      bool
	}{
		{"v1.0.1", "1.0.0", true},
		{"v1.1.0", "1.0.9", true},
		{"v2.0.0", "1.9.9", true},
		{"v1.0.0", "1.0.0", false},
		{"v0.9.9", "1.0.0", false},
		{"latest", "1.0.0", false},
	} {
		if got := isVersionNewer(test.candidate, test.current); got != test.want {
			t.Fatalf("isVersionNewer(%q, %q) = %t, want %t", test.candidate, test.current, got, test.want)
		}
	}
}

func TestReleaseAssetMatching(t *testing.T) {
	if !releaseAssetMatches("ishell_1.0.1_Windows_x86_64.zip", "v1.0.1", "windows", "amd64") {
		t.Fatal("Windows AMD64 release asset should match")
	}
	if !releaseAssetMatches("ishell_1.0.1_Darwin_arm64.zip", "v1.0.1", "darwin", "arm64") {
		t.Fatal("macOS ARM64 release asset should match")
	}
	if releaseAssetMatches("ishell_1.0.1_Linux_x86_64.zip", "v1.0.1", "windows", "amd64") {
		t.Fatal("different operating system should not match")
	}
}

func TestReleaseChecksumVerification(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "ishell_1.0.1_Windows_x86_64.zip")
	contents := []byte("release archive")
	if err := os.WriteFile(archive, contents, 0600); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(contents)
	checksums := filepath.Join(dir, "checksums.txt")
	if err := os.WriteFile(checksums, []byte(hex.EncodeToString(hash[:])+"  "+filepath.Base(archive)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyReleaseChecksum(archive, checksums, filepath.Base(archive)); err != nil {
		t.Fatal(err)
	}
}

func TestQuickCommandFormPersistsEncryptedVaultData(t *testing.T) {
	dir := t.TempDir()
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), key: bytes.Repeat([]byte{1}, 32), salt: bytes.Repeat([]byte{2}, 16), password: true}
	m := newModel(s, vaultData{}, settings{})
	m.mode = commandMode
	m.commandGroupStack = []string{"tools"}
	m.screen, m.formValues = commandFormScreen, []string{"Start Codex", "cd C:\\work && codex"}
	m.submitForm()

	if len(m.data.Commands) != 1 || m.data.Commands[0].GroupID != "tools" || m.data.Commands[0].Platform != runtime.GOOS || m.data.Commands[0].CreatedAt == "" {
		t.Fatalf("unexpected quick command: %#v", m.data.Commands)
	}
	contents, err := os.ReadFile(s.vaultPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(contents), "Start Codex") || strings.Contains(string(contents), "cd C:\\work") {
		t.Fatal("quick command should be stored in the encrypted vault")
	}
	var file vaultFile
	if err := json.Unmarshal(contents, &file); err != nil {
		t.Fatal(err)
	}
	plaintext, err := decrypt(s.key, file)
	if err != nil {
		t.Fatal(err)
	}
	var restored vaultData
	if err := json.Unmarshal(plaintext, &restored); err != nil {
		t.Fatal(err)
	}
	if len(restored.Commands) != 1 || restored.Commands[0].Command != "cd C:\\work && codex" {
		t.Fatalf("quick command was not recovered from the vault: %#v", restored.Commands)
	}
}

func TestCrossPlatformCommandIsMarkedAndCannotRun(t *testing.T) {
	target := "windows"
	if runtime.GOOS == target {
		target = "linux"
	}
	m := newModel(nil, vaultData{Commands: []quickCommand{{ID: "foreign", Name: "Foreign", Command: "echo no", Platform: target}}}, settings{})
	m.mode = commandMode
	if got := m.rows()[0].label; !strings.Contains(got, "[x] ") {
		t.Fatalf("cross-platform command label = %q", got)
	}
	cmd := m.startCommand("foreign")
	if cmd == nil {
		t.Fatal("cross-platform command should return a mismatch message")
	}
	message, ok := cmd().(commandPlatformMismatchMsg)
	if !ok || message.target != target || message.current != runtime.GOOS {
		t.Fatalf("unexpected command message: %#v", message)
	}
}

func TestNumberedRowsStartAtOneAndSkipActions(t *testing.T) {
	m := newModel(nil, vaultData{
		Groups:   []group{{ID: "group", Name: "Group"}},
		Sessions: []session{{ID: "session", Name: "Session"}},
	}, settings{})
	rows := m.rows()
	if !strings.HasPrefix(rows[0].label, "[1] ") || !strings.HasPrefix(rows[1].label, "[2] ") || strings.HasPrefix(rows[2].label, "[") {
		t.Fatalf("unexpected numbered rows: %#v", rows)
	}
}

func TestNumericShortcutsActivateShellAndCommandGroups(t *testing.T) {
	m := newModel(nil, vaultData{
		Groups:   []group{{ID: "group", Name: "Group"}},
		Sessions: []session{{ID: "session", Name: "Session", Host: "example.test"}},
	}, settings{})
	updated, _ := m.updateMenu(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if got := updated.(model).groupStack; !slices.Equal(got, []string{"group"}) {
		t.Fatalf("shortcut 1 group stack = %#v", got)
	}
	if _, command := m.updateMenu(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}}); command == nil {
		t.Fatal("shortcut 2 should trigger the session")
	}

	m = newModel(nil, vaultData{
		CommandGroups: []commandGroup{{ID: "group", Name: "Group"}},
		Commands:      []quickCommand{{ID: "command", Name: "Command", Command: "echo ok", Platform: runtime.GOOS}},
	}, settings{})
	m.mode = commandMode
	updated, _ = m.updateMenu(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if got := updated.(model).commandGroupStack; !slices.Equal(got, []string{"group"}) {
		t.Fatalf("shortcut 1 command group stack = %#v", got)
	}
	if _, command := m.updateMenu(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}}); command == nil {
		t.Fatal("shortcut 2 should trigger the quick command")
	}

	rows := make([]menuRow, 10)
	for index := range rows {
		rows[index] = menuRow{kind: sessionRow, id: strconv.Itoa(index + 1)}
	}
	if row, found := numberedRow(rows, "0"); !found || row.id != "10" {
		t.Fatalf("shortcut 0 should select item 10: %#v, %t", row, found)
	}
}

func TestDeleteQuickCommandAndProtectNonEmptyCommandGroup(t *testing.T) {
	dir := t.TempDir()
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), key: bytes.Repeat([]byte{1}, 32), salt: bytes.Repeat([]byte{2}, 16), password: true}
	m := newModel(s, vaultData{Commands: []quickCommand{{ID: "command", Name: "Command", Command: "echo ok", Platform: runtime.GOOS}}}, settings{})
	m.pending, m.screen = menuRow{kind: commandRow, id: "command"}, confirmScreen
	updated, _ := m.updateConfirm(tea.KeyMsg{Type: tea.KeyEnter})
	if got := updated.(model).data.Commands; len(got) != 0 {
		t.Fatalf("quick command was not deleted: %#v", got)
	}

	m = newModel(s, vaultData{
		CommandGroups: []commandGroup{{ID: "group", Name: "Group"}},
		Commands:      []quickCommand{{ID: "command", GroupID: "group", Name: "Command", Command: "echo ok", Platform: runtime.GOOS}},
	}, settings{})
	m.pending, m.screen = menuRow{kind: commandGroupRow, id: "group"}, confirmScreen
	updated, _ = m.updateConfirm(tea.KeyMsg{Type: tea.KeyEnter})
	result := updated.(model)
	if len(result.data.CommandGroups) != 1 || result.message == "" {
		t.Fatalf("non-empty command group should not be deleted: %#v", result)
	}
}

func TestConfirmationViewsExposeExplicitCancelAction(t *testing.T) {
	m := newModel(nil, vaultData{}, settings{Language: "en"})
	m.pending = menuRow{label: "Connection"}
	m.restorePath = "/tmp/backup.zip"
	m.pendingCloudBackup = webDAVArchive{Name: "backup.zip"}
	for _, view := range []string{m.confirmView(), m.restoreConfirmView(), m.webDAVRestoreConfirmView(), m.webDAVDeleteConfirmView()} {
		if !strings.Contains(view, "[Cancel]") {
			t.Fatalf("confirmation view has no cancel action: %q", view)
		}
	}
	m.screen, m.confirmAction = confirmScreen, 0
	updated, _ := m.updateConfirm(tea.KeyMsg{Type: tea.KeyDown})
	updated, _ = updated.(model).updateConfirm(tea.KeyMsg{Type: tea.KeyEnter})
	if result := updated.(model); result.screen != menuScreen {
		t.Fatalf("selected cancel action should leave confirmation without changes: %#v", result)
	}
}

func TestQuickCommandProcessUsesPowerShellAliasesAndKeepsWindowsShellOpen(t *testing.T) {
	command := quickCommandProcess("ls")
	if runtime.GOOS == "windows" {
		if !slices.Contains(command.Args, "-NoExit") || !slices.Contains(command.Args, "ls") {
			t.Fatalf("PowerShell command args = %#v", command.Args)
		}
		command = quickCommandProcess("cd C:\\work && codex")
		if got, want := command.Args, []string{"cmd.exe", "/D", "/S", "/K", "cd C:\\work && codex"}; !slices.Equal(got, want) {
			t.Fatalf("Windows command args = %#v, want %#v", got, want)
		}
		return
	}
	if len(command.Args) != 3 || command.Args[1] != "-lc" || command.Args[2] != "ls" {
		t.Fatalf("unexpected Unix command args: %#v", command.Args)
	}
}

func TestCommandPlaceholdersPromptOnceAndAllowEmptyValues(t *testing.T) {
	template := "shutdown -s -t {{时间}} && echo {{地点}} {{ 时间 }}"
	if got, want := commandPlaceholderNames(template), []string{"时间", "地点"}; !slices.Equal(got, want) {
		t.Fatalf("placeholder names = %#v, want %#v", got, want)
	}
	if got, want := applyCommandParameters(template, []string{"时间", "地点"}, []string{"", "Shanghai"}), "shutdown -s -t  && echo Shanghai "; got != want {
		t.Fatalf("command parameters = %q, want %q", got, want)
	}
}

func TestCommandWithPlaceholdersOpensParameterForm(t *testing.T) {
	m := newModel(nil, vaultData{Commands: []quickCommand{{ID: "shutdown", Name: "Schedule shutdown", Command: "shutdown -s -t {{seconds}}", Platform: runtime.GOOS}}}, settings{})
	if cmd := m.startCommand("shutdown"); cmd != nil {
		t.Fatal("command with placeholders should prompt before executing")
	}
	if m.screen != commandArgumentsScreen || !slices.Equal(m.commandParameters, []string{"seconds"}) || len(m.formValues) != 1 {
		t.Fatalf("unexpected parameter form state: %#v", m)
	}
}

func TestGroupPathIncludesEveryOpenGroup(t *testing.T) {
	model := newModel(nil, vaultData{Groups: []group{
		{ID: "production", Name: "Production"},
		{ID: "database", ParentID: "production", Name: "Database"},
	}}, settings{Language: "en"})
	model.groupStack = []string{"production", "database"}
	if got, want := model.groupPath(), "Connections / Production / Database"; got != want {
		t.Fatalf("group path = %q, want %q", got, want)
	}
}

func TestAskpassServerRequiresToken(t *testing.T) {
	server, err := startAskpassServer(sessionSecrets{Password: "session-secret", Script: "echo ready"})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	connection, err := net.Dial("tcp", server.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(connection, server.token); err != nil {
		t.Fatal(err)
	}
	contents, err := bufio.NewReader(connection).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var secrets sessionSecrets
	if err := json.Unmarshal([]byte(contents), &secrets); err != nil {
		t.Fatal(err)
	}
	if secrets.Password != "session-secret" || secrets.Script != "echo ready" {
		t.Fatalf("unexpected secrets: %#v", secrets)
	}
	connection.Close()
}

func TestWebDAVUploadAndPull(t *testing.T) {
	backupName := "ishell-20260717-120000"
	var uploaded []byte
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		user, password, ok := request.BasicAuth()
		if !ok || user != "alice" || password != "secret" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch request.Method {
		case "MKCOL":
			writer.WriteHeader(http.StatusCreated)
		case "PUT":
			uploaded, _ = io.ReadAll(request.Body)
			writer.WriteHeader(http.StatusCreated)
		case "PROPFIND":
			writer.Header().Set("Content-Type", "application/xml")
			writer.WriteHeader(207)
			fmt.Fprintf(writer, `<multistatus xmlns="DAV:"><response><href>/backups/%s/</href></response></multistatus>`, backupName)
		case "GET":
			writer.WriteHeader(http.StatusOK)
			writer.Write(uploaded)
		default:
			writer.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	config := webDAVConfig{URL: server.URL, Path: "backups", Username: "alice", Password: "secret"}
	if err := uploadWebDAVBackup(config, backupName, []byte("encrypted-vault"), 0); err != nil {
		t.Fatal(err)
	}
	if string(uploaded) != "encrypted-vault" {
		t.Fatalf("unexpected upload: %q", uploaded)
	}
	local := t.TempDir()
	pulled, err := pullNewWebDAVBackups(config, local, 0)
	if err != nil {
		t.Fatal(err)
	}
	if pulled != 1 {
		t.Fatalf("pulled %d backups", pulled)
	}
	contents, err := os.ReadFile(filepath.Join(local, backupName, "vault.json"))
	if err != nil || string(contents) != "encrypted-vault" {
		t.Fatalf("unexpected pulled vault: %q, %v", contents, err)
	}
}

func TestWebDAVArchiveRoundTripAndPermissionTest(t *testing.T) {
	file, err := encrypt(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 16), true, []byte(`{"groups":[{"name":"production"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	vaultContents, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	archiveContents, err := archiveVault(vaultContents)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(archiveContents), int64(len(archiveContents)))
	if err != nil {
		t.Fatal(err)
	}
	entries := make(map[string]bool)
	var metadata vaultBackupMetadata
	for _, entry := range archive.File {
		entries[entry.Name] = true
		if entry.Name == "metadata.json" {
			reader, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			contents, err := io.ReadAll(reader)
			closeErr := reader.Close()
			if err != nil || closeErr != nil {
				t.Fatalf("read backup metadata: %v %v", err, closeErr)
			}
			if err := json.Unmarshal(contents, &metadata); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !entries["metadata.json"] || !entries["vault.enc"] || entries["vault.json"] {
		t.Fatalf("unexpected backup entries: %#v", entries)
	}
	if metadata.BackupVersion != 1 || metadata.VaultVersion != vaultVersion || metadata.CreatedAt == "" || metadata.SourceHost == "" || metadata.AppVersion != appVersion {
		t.Fatalf("unexpected backup metadata: %#v", metadata)
	}
	if vault, err := extractVaultArchive(archiveContents); err != nil || string(vault) != string(vaultContents) {
		t.Fatalf("archive extraction = %q, %v", vault, err)
	}
	name := "backup-user-20260717230000.zip"
	var stored []byte
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.Method {
		case "MKCOL":
			writer.WriteHeader(http.StatusCreated)
		case "PUT":
			stored, _ = io.ReadAll(request.Body)
			writer.WriteHeader(http.StatusCreated)
		case "DELETE":
			writer.WriteHeader(http.StatusNoContent)
		case "PROPFIND":
			writer.Header().Set("Content-Type", "application/xml")
			writer.WriteHeader(207)
			fmt.Fprintf(writer, `<multistatus xmlns="DAV:"><response><href>/backups/%s</href></response></multistatus>`, name)
		case "GET":
			writer.WriteHeader(http.StatusOK)
			writer.Write(stored)
		default:
			writer.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	config := webDAVConfig{URL: server.URL, Path: "backups"}
	if err := testWebDAV(config); err != nil {
		t.Fatal(err)
	}
	if err := uploadWebDAVArchive(config, name, archiveContents, 0); err != nil {
		t.Fatal(err)
	}
	archives, err := listWebDAVArchives(config)
	if err != nil || len(archives) != 1 || archives[0].Name != name {
		t.Fatalf("archives = %#v, %v", archives, err)
	}
	downloaded, err := downloadWebDAVArchive(config, name)
	if err != nil || !bytes.Equal(downloaded, archiveContents) {
		t.Fatalf("downloaded archive = %d bytes, %v", len(downloaded), err)
	}
}

func TestDeleteWebDAVArchive(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != "DELETE" || request.URL.Path != "/backups/archive.zip" {
			t.Fatalf("delete request = %s %s", request.Method, request.URL.Path)
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	if err := deleteWebDAVArchive(webDAVConfig{URL: server.URL, Path: "backups"}, "archive.zip"); err != nil {
		t.Fatal(err)
	}
}

func TestPullNewWebDAVArchives(t *testing.T) {
	const name = "host-user-20260718120000-auto.zip"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.Method {
		case "PROPFIND":
			if request.URL.Path != "/backups/" {
				t.Fatalf("archive collection path = %q", request.URL.Path)
			}
			writer.Header().Set("Content-Type", "application/xml")
			writer.WriteHeader(207)
			fmt.Fprintf(writer, `<multistatus xmlns="DAV:"><response><href>/backups/%s</href></response></multistatus>`, name)
		case "GET":
			if request.URL.Path != "/backups/"+name {
				t.Fatalf("archive download path = %q", request.URL.Path)
			}
			_, _ = writer.Write([]byte("archive"))
		default:
			t.Fatalf("unexpected method %s", request.Method)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	pulled, err := pullNewWebDAVArchives(webDAVConfig{URL: server.URL, Path: "backups"}, dir, 0)
	if err != nil || pulled != 1 {
		t.Fatalf("pulled = %d, %v", pulled, err)
	}
	contents, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(contents) != "archive" {
		t.Fatalf("downloaded archive = %q, %v", contents, err)
	}
}

func TestMissingWebDAVBackupCollectionIsEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != "PROPFIND" {
			t.Fatalf("unexpected request method: %s", request.Method)
		}
		writer.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	config := webDAVConfig{URL: server.URL, Path: "ishell"}
	if backups, err := listWebDAVBackups(config); err != nil || len(backups) != 0 {
		t.Fatalf("legacy backups = %#v, %v", backups, err)
	}
	if archives, err := listWebDAVArchives(config); err != nil || len(archives) != 0 {
		t.Fatalf("archives = %#v, %v", archives, err)
	}
}

func TestWebDAVArchiveNameUsesLocalHostAndBackupLabel(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	name := webDAVArchiveName(webDAVConfig{URL: "https://git.perfy576.com:8444", Username: "perfy576"}, time.Date(2026, 7, 17, 23, 50, 54, 0, time.UTC), "manual")
	want := safeArchiveNamePart(host) + "-perfy576-20260717235054-manual.zip"
	if name != want {
		t.Fatalf("archive name = %q, want %q", name, want)
	}
	if _, err := validateBackupLabel("project release"); err != nil {
		t.Fatal(err)
	}
	if label, err := validateBackupLabel(""); err != nil || label != "manual" {
		t.Fatalf("empty manual label = %q, %v", label, err)
	}
	for _, invalid := range []string{"bad/name", "bad*name", "trailing. "} {
		if _, err := validateBackupLabel(invalid); err == nil {
			t.Fatalf("label %q should be rejected", invalid)
		}
	}
	if label, err := validateBackupLabel("\x00bad"); err != nil || label != "bad" {
		t.Fatalf("null characters should be removed: %q, %v", label, err)
	}
}

func TestManualBackupPromptsForLabel(t *testing.T) {
	m := newModel(nil, vaultData{}, settings{})
	m.screen, m.formValues = backupSettingsScreen, m.backupFormValues()
	updated, _ := m.updateForm(tea.KeyMsg{Type: tea.KeyCtrlB})
	result := updated.(model)
	if result.screen != backupLabelScreen || len(result.formValues) != 1 || result.formValues[0] != "" || len(result.manualBackupValues) != 6 {
		t.Fatalf("manual backup should prompt for a label: %#v", result)
	}
}

func TestIncompleteBackupSettingsFormReturnsErrorInsteadOfPanicking(t *testing.T) {
	m := newModel(nil, vaultData{}, settings{})
	if err := m.saveBackupSettingsValues([]string{""}); err == nil {
		t.Fatal("incomplete backup settings should return an error")
	}
}

func TestManualBackupEmptyLabelDoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	m := newModel(&store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), settingsPath: filepath.Join(dir, "settings.json")}, vaultData{}, settings{})
	m.screen, m.formValues = backupSettingsScreen, m.backupFormValues()
	updated, _ := m.updateForm(tea.KeyMsg{Type: tea.KeyCtrlB})
	updated, _ = updated.(model).updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	updated, _ = updated.(model).updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	result := updated.(model)
	if result.screen != backupSettingsScreen || result.message == "" {
		t.Fatalf("empty manual backup result = %#v", result)
	}
}

func TestWebDAVToggleDisablesSyncAndKeepsLegacyConfigurationsEnabled(t *testing.T) {
	disabled := false
	if (webDAVConfig{URL: "https://example.test", Enabled: &disabled}).configured() {
		t.Fatal("disabled WebDAV configuration should not sync")
	}
	if !(webDAVConfig{URL: "https://example.test"}).configured() {
		t.Fatal("legacy WebDAV configuration should remain enabled")
	}
}

func TestWebDAVURLNormalizesInvisibleAndFullWidthCharacters(t *testing.T) {
	value, err := webDAVURL(webDAVConfig{URL: "\x00\x00\ufeffhttps\uff1a\uff0f\uff0fexample.test\u200b", Path: "ishell"})
	if err != nil {
		t.Fatal(err)
	}
	if value != "https://example.test/ishell" {
		t.Fatalf("normalized WebDAV URL = %q", value)
	}
}

func TestExistingWebDAVCollectionIsProbedBeforeCreation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/ishell/" {
			t.Fatalf("collection request path = %q", request.URL.Path)
		}
		if request.Method == "MKCOL" {
			t.Fatal("existing collection should not be created again")
		}
		if request.Method != "PROPFIND" || request.Header.Get("Depth") != "0" {
			t.Fatalf("unexpected collection probe: %s depth=%q", request.Method, request.Header.Get("Depth"))
		}
		writer.WriteHeader(207)
	}))
	defer server.Close()
	if err := ensureWebDAVCollection(webDAVConfig{URL: server.URL, Path: "ishell"}); err != nil {
		t.Fatal(err)
	}
}

func TestWebDAVSettingsUseNestedScreenAndHaveToggle(t *testing.T) {
	s := &store{settingsPath: filepath.Join(t.TempDir(), "settings.json")}
	m := newModel(s, vaultData{WebDAV: webDAVConfig{URL: "https://example.test"}}, settings{})
	m.screen, m.formField, m.formValues = backupSettingsScreen, 4, m.backupFormValues()
	m.formValues[3] = "draft-password"

	updated, _ := m.updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	nested := updated.(model)
	if nested.screen != webDAVSettingsScreen || len(nested.formValues) != 7 {
		t.Fatalf("WebDAV configuration should open in its own screen: %#v", nested)
	}
	if nested.formValues[0] != "enabled" {
		t.Fatalf("legacy configuration should open as enabled, got %q", nested.formValues[0])
	}
	if nested.data.BackupPassword != "" || len(nested.backupFormDraft) != 6 || nested.backupFormDraft[3] != "draft-password" {
		t.Fatalf("opening WebDAV settings should preserve, not save, the backup draft: %#v", nested)
	}

	updated, _ = nested.updateForm(tea.KeyMsg{Type: tea.KeyLeft})
	if got := updated.(model).formValues[0]; got != "disabled" {
		t.Fatalf("toggle = %q, want disabled", got)
	}
}

func TestWebDAVSettingsCanBeSavedBeforeBackupPassword(t *testing.T) {
	dir := t.TempDir()
	vaultPassword := []byte("vault-password")
	salt := bytes.Repeat([]byte{1}, 16)
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), key: deriveKey(vaultPassword, salt), salt: salt, password: true}
	m := newModel(s, vaultData{}, settings{})
	m.formValues = []string{"enabled", "https://example.test", "ishell", "alice", "secret", "Test configuration", "Cloud backups"}
	if err := m.saveWebDAVSettings(); err != nil {
		t.Fatalf("save WebDAV settings before setting backup password: %v", err)
	}
	restored, err := s.unlock(vaultPassword)
	if err != nil {
		t.Fatal(err)
	}
	if !restored.WebDAV.configured() || restored.WebDAV.URL != "https://example.test" || restored.WebDAV.Path != "ishell" || restored.WebDAV.Username != "alice" || restored.WebDAV.Password != "secret" {
		t.Fatal("WebDAV settings were not persisted")
	}
}

func TestBackupWithoutPasswordKeepsSavedWebDAVSettings(t *testing.T) {
	dir := t.TempDir()
	vaultPassword := []byte("vault-password")
	salt := bytes.Repeat([]byte{1}, 16)
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), settingsPath: filepath.Join(dir, "settings.json"), key: deriveKey(vaultPassword, salt), salt: salt, password: true}
	m := newModel(s, vaultData{}, settings{Language: "en"})
	m.screen, m.formField, m.formValues = backupSettingsScreen, 4, m.backupFormValues()

	updated, _ := m.updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	webDAV := updated.(model)
	webDAV.formValues = []string{"enabled", "https://example.test", "ishell", "alice", "secret", "Test configuration", "Cloud backups"}
	webDAV.formField = len(webDAV.formValues)
	updated, _ = webDAV.updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	backup := updated.(model)
	if backup.screen != backupSettingsScreen || !backup.data.WebDAV.configured() || backup.data.BackupPassword != "" {
		t.Fatalf("WebDAV save before backup password = %#v", backup)
	}

	updated, _ = backup.updateForm(tea.KeyMsg{Type: tea.KeyCtrlB})
	updated, _ = updated.(model).updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	updated, _ = updated.(model).updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	result := updated.(model)
	if !strings.Contains(result.message, "set a backup password") {
		t.Fatalf("backup without password should fail: %#v", result)
	}
	restored, err := s.unlock(vaultPassword)
	if err != nil || !restored.WebDAV.configured() || restored.WebDAV.URL != "https://example.test" {
		t.Fatalf("backup failure cleared saved WebDAV settings: %#v, %v", restored.WebDAV, err)
	}
}

func TestWebDAVFocusChangeClearsTestMessage(t *testing.T) {
	m := newModel(nil, vaultData{}, settings{})
	m.screen, m.formField = webDAVSettingsScreen, 5
	m.formValues = []string{"enabled", "https://example.test", "", "", "", "Test configuration", "Cloud backups"}
	m.message = "WebDAV test succeeded."
	updated, _ := m.updateForm(tea.KeyMsg{Type: tea.KeyDown})
	result := updated.(model)
	if result.formField != 6 || result.message != "" {
		t.Fatalf("focus change should clear test message: %#v", result)
	}
}

func TestCloudBackupsUsesCurrentWebDAVFormConfiguration(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != "PROPFIND" || request.URL.Path != "/ishell/" {
			t.Fatalf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/xml")
		writer.WriteHeader(207)
		fmt.Fprint(writer, `<multistatus xmlns="DAV:"></multistatus>`)
	}))
	defer server.Close()

	dir := t.TempDir()
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), key: bytes.Repeat([]byte{1}, 32), salt: bytes.Repeat([]byte{2}, 16), password: true}
	m := newModel(s, vaultData{BackupPassword: "backup-password"}, settings{})
	m.screen, m.formField = webDAVSettingsScreen, 6
	m.formValues = []string{"enabled", server.URL, "ishell", "", "", "Test configuration", "Cloud backups"}
	updated, command := m.updateForm(tea.KeyMsg{Type: tea.KeyEnter})
	if updated.(model).screen != webDAVBackupsScreen {
		t.Fatal("cloud backup action should open the backup list")
	}
	if message, ok := command().(webDAVBackupsMsg); !ok || message.err != nil {
		t.Fatalf("cloud backup list result = %#v", message)
	}
	if s.exists() {
		t.Fatal("opening cloud backups should not save the WebDAV form")
	}
	updated, _ = updated.(model).updateWebDAVBackups(tea.KeyMsg{Type: tea.KeyEsc})
	returned := updated.(model)
	if returned.screen != webDAVSettingsScreen || returned.formField != 6 || returned.formValues[1] != server.URL || returned.cloudWebDAVConfigSet {
		t.Fatalf("returning from cloud backups should restore the unsaved WebDAV draft: %#v", returned)
	}
}

func TestWebDAVBackupCursorMovementClearsMessage(t *testing.T) {
	m := newModel(nil, vaultData{}, settings{})
	m.screen, m.cursor, m.message = webDAVBackupsScreen, 0, "WebDAV backup list failed: 400 Bad Request"
	updated, _ := m.updateWebDAVBackups(tea.KeyMsg{Type: tea.KeyDown})
	if got := updated.(model).message; got != "" {
		t.Fatalf("backup navigation should clear message, got %q", got)
	}
}

func TestWebDAVBackupDeleteRequiresConfirmation(t *testing.T) {
	m := newModel(nil, vaultData{}, settings{})
	m.screen = webDAVBackupsScreen
	m.cloudBackups = []webDAVArchive{{Name: "backup.zip"}}
	updated, command := m.updateWebDAVBackups(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	result := updated.(model)
	if command != nil || result.screen != webDAVDeleteConfirmScreen || result.pendingCloudBackup.Name != "backup.zip" {
		t.Fatalf("delete should require confirmation: %#v", result)
	}
	updated, _ = result.updateWebDAVDeleteConfirm(tea.KeyMsg{Type: tea.KeyEsc})
	if updated.(model).screen != webDAVBackupsScreen {
		t.Fatal("canceling delete should return to the backup list")
	}
}

func TestRestoreReplacesVaultOnlyAfterValidation(t *testing.T) {
	dir := t.TempDir()
	password := []byte("backup-password")
	salt := bytes.Repeat([]byte{2}, 16)
	s := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), key: deriveKey(password, salt), salt: salt, password: true}
	backupData := vaultData{Sessions: []session{{ID: "backup", Name: "Backup session"}}}
	if err := s.save(backupData); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(dir, "backup")
	if err := os.Mkdir(backupDir, 0700); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(s.vaultPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "vault.json"), contents, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.save(vaultData{Sessions: []session{{ID: "current", Name: "Current session"}}}); err != nil {
		t.Fatal(err)
	}
	restored, err := s.restore(backupDir, password)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Sessions) != 1 || restored.Sessions[0].ID != "backup" {
		t.Fatalf("unexpected restored data: %#v", restored)
	}
	if _, err := s.restore(filepath.Join(dir, "missing"), password); err == nil {
		t.Fatal("missing backup should not restore")
	}
}

func TestRestoreUsesWebDAVBackupPassword(t *testing.T) {
	dir := t.TempDir()
	backupPassword := []byte("backup-password")
	sourcePassword := []byte("source-password")
	sourceSalt := bytes.Repeat([]byte{2}, 16)
	sourceDir := filepath.Join(dir, "source")
	source := &store{dir: sourceDir, vaultPath: filepath.Join(sourceDir, "vault.json"), settingsPath: filepath.Join(sourceDir, "settings.json"), key: deriveKey(sourcePassword, sourceSalt), salt: sourceSalt, password: true}
	want := vaultData{Sessions: []session{{ID: "backup", Name: "Backup session"}}}
	if err := source.save(want); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(dir, "backups")
	if _, err := source.backup(settings{BackupDir: backupDir}, want.WebDAV, string(backupPassword), "manual"); err != nil {
		t.Fatal(err)
	}
	archives, err := filepath.Glob(filepath.Join(backupDir, "*.zip"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("backup archive = %#v, %v", archives, err)
	}
	localPassword := []byte("target-password")
	localSalt := bytes.Repeat([]byte{3}, 16)
	targetDir := filepath.Join(dir, "target")
	target := &store{dir: targetDir, vaultPath: filepath.Join(targetDir, "vault.json"), key: deriveKey(localPassword, localSalt), salt: localSalt, password: true}
	if err := target.save(vaultData{Sessions: []session{{ID: "local", Name: "Local session"}}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(target.vaultPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.restore(archives[0], []byte("wrong-password")); err == nil {
		t.Fatal("wrong backup password restored the vault")
	}
	afterFailedRestore, err := os.ReadFile(target.vaultPath)
	if err != nil || !bytes.Equal(before, afterFailedRestore) {
		t.Fatalf("failed restore changed vault: %v", err)
	}

	restored, err := target.restore(archives[0], backupPassword)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Sessions) != 1 || restored.Sessions[0].ID != "backup" {
		t.Fatalf("unexpected restored data: %#v", restored)
	}
	if !bytes.Equal(target.salt, localSalt) || !target.password {
		t.Fatalf("restored vault should retain local protection = salt %x, password %v", target.salt, target.password)
	}
	if _, err := target.unlock(localPassword); err != nil {
		t.Fatalf("restored vault could not be reopened with local startup password: %v", err)
	}
}

func TestBackupRestorePreservesCrossPlatformQuickCommands(t *testing.T) {
	dir := t.TempDir()
	backupPassword := "backup-password"
	sourcePassword := []byte("source-password")
	sourceSalt := bytes.Repeat([]byte{9}, 16)
	sourceDir := filepath.Join(dir, "source")
	foreignPlatform := "darwin"
	if runtime.GOOS == "darwin" {
		foreignPlatform = "windows"
	}
	want := vaultData{
		Sessions: []session{{ID: "session", Name: "Shared SSH", Protocol: "ssh", Host: "example.test", Port: "22"}},
		Scripts:  []initScript{{ID: "script", Name: "Shared init", Interpreter: "sh", Content: "cd /srv"}},
		Commands: []quickCommand{
			{ID: "local", Name: "Local", Command: "echo local", Platform: runtime.GOOS},
			{ID: "foreign", Name: "Foreign", Command: "echo foreign", Platform: foreignPlatform},
		},
	}
	source := &store{dir: sourceDir, vaultPath: filepath.Join(sourceDir, "vault.json"), settingsPath: filepath.Join(sourceDir, "settings.json"), key: deriveKey(sourcePassword, sourceSalt), salt: sourceSalt, password: true}
	if err := source.save(want); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(dir, "backups")
	if _, err := source.backup(settings{BackupDir: backupDir}, want.WebDAV, backupPassword, "cross-platform"); err != nil {
		t.Fatal(err)
	}
	archives, err := filepath.Glob(filepath.Join(backupDir, "*.zip"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("backup archive = %#v, %v", archives, err)
	}
	targetSalt := bytes.Repeat([]byte{10}, 16)
	targetDir := filepath.Join(dir, "target")
	target := &store{dir: targetDir, vaultPath: filepath.Join(targetDir, "vault.json"), key: deriveKey([]byte("target-password"), targetSalt), salt: targetSalt, password: true}
	if err := target.save(vaultData{}); err != nil {
		t.Fatal(err)
	}
	restored, err := target.restore(archives[0], []byte(backupPassword))
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Sessions) != 1 || len(restored.Scripts) != 1 || len(restored.Commands) != 2 {
		t.Fatalf("cross-platform data was lost: %#v", restored)
	}
	if restored.Commands[0].Platform != runtime.GOOS || restored.Commands[1].Platform != foreignPlatform {
		t.Fatalf("command platforms changed during restore: %#v", restored.Commands)
	}
	m := newModel(target, restored, settings{})
	m.mode = commandMode
	rows := m.commandRows()
	if !strings.Contains(rows[1].label, "[x] ") {
		t.Fatalf("foreign command is not marked unavailable: %#v", rows)
	}
	if strings.Contains(rows[0].label, "[x] ") {
		t.Fatalf("local command was incorrectly marked unavailable: %#v", rows)
	}
}

func TestRestoreDeviceBoundBackupRejectsDifferentSystemKey(t *testing.T) {
	dir := t.TempDir()
	salt := bytes.Repeat([]byte{2}, 16)
	source := &store{dir: dir, vaultPath: filepath.Join(dir, "backup.json"), key: bytes.Repeat([]byte{1}, 32), salt: salt}
	if err := source.save(vaultData{}); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(source.vaultPath)
	if err != nil {
		t.Fatal(err)
	}
	target := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), key: bytes.Repeat([]byte{3}, 32), salt: bytes.Repeat([]byte{4}, 16)}
	if _, err := target.restoreVaultContents(backup, nil); err == nil {
		t.Fatal("device-bound backup decrypted with a different system key")
	}
}

func TestLegacyNoPasswordRestoreRequiresCurrentVaultPassword(t *testing.T) {
	dir := t.TempDir()
	key := bytes.Repeat([]byte{1}, 32)
	source := &store{dir: dir, vaultPath: filepath.Join(dir, "backup.json"), key: key, salt: bytes.Repeat([]byte{2}, 16)}
	if err := source.save(vaultData{Sessions: []session{{ID: "legacy", Name: "Legacy session"}}}); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(source.vaultPath)
	if err != nil {
		t.Fatal(err)
	}
	target := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), key: key, salt: bytes.Repeat([]byte{3}, 16)}
	if _, err := target.restoreVaultContents(contents, []byte("not-a-password")); err == nil {
		t.Fatal("legacy no-password vault accepted a non-empty password")
	}
	if _, err := target.restoreVaultContents(contents, nil); err == nil {
		t.Fatal("legacy no-password vault accepted an empty password")
	}
}

func TestRestoreRejectsUnsupportedVaultVersion(t *testing.T) {
	file, err := encrypt(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 16), true, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	file.Version = vaultVersion + 1
	contents, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	target := &store{dir: dir, vaultPath: filepath.Join(dir, "vault.json"), key: bytes.Repeat([]byte{1}, 32), salt: bytes.Repeat([]byte{2}, 16), password: true}
	if _, err := target.restoreVaultContents(contents, []byte("password")); err == nil {
		t.Fatal("unsupported vault version was restored")
	}
}
