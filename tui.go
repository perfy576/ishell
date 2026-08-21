package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
)

type screen int

const (
	menuScreen screen = iota
	sessionFormScreen
	groupFormScreen
	commandFormScreen
	commandGroupFormScreen
	commandArgumentsScreen
	settingsScreen
	backupSettingsScreen
	backupLabelScreen
	webDAVSettingsScreen
	webDAVBackupsScreen
	webDAVRestoreConfirmScreen
	webDAVDeleteConfirmScreen
	languageSettingsScreen
	changeVaultPasswordScreen
	confirmScreen
	restoreConfirmScreen
	restorePasswordScreen
	scriptPickerScreen
	scriptFormScreen
)

type rowKind int

const (
	groupRow rowKind = iota
	sessionRow
	actionRow
	scriptRow
	commandGroupRow
	commandRow
)

type rootMode int

const (
	shellMode rootMode = iota
	commandMode
)

type menuRow struct {
	kind  rowKind
	label string
	id    string
}

type model struct {
	store                 *store
	data                  vaultData
	settings              settings
	screen                screen
	groupStack            []string
	commandGroupStack     []string
	mode                  rootMode
	cursor                int
	formField             int
	formValues            []string
	manualBackupValues    []string
	backupFormDraft       []string
	webDAVFormDraft       []string
	message               string
	pending               menuRow
	editing               menuRow
	scriptEditingID       string
	returnToSession       bool
	sessionFormValues     []string
	restorePath           string
	commandToRun          quickCommand
	commandParameters     []string
	cloudBackups          []webDAVArchive
	cloudWebDAVConfig     webDAVConfig
	cloudWebDAVConfigSet  bool
	pendingCloudBackup    webDAVArchive
	confirmAction         int
	restoreContents       []byte
	restoreFromWebDAV     bool
	restoreLegacyNoPass   bool
	restoreLegacyPassword bool
	width                 int
	height                int
}

type backupTickMsg struct{}
type remoteSyncMsg struct {
	pulled int
	err    error
}
type scriptEditedMsg struct {
	content string
	err     error
}
type commandEndedMsg struct {
	ran bool
	err error
}
type commandPlatformMismatchMsg struct {
	target  string
	current string
}
type webDAVTestMsg struct{ err error }
type webDAVBackupsMsg struct {
	backups []webDAVArchive
	err     error
}
type webDAVRestoreMsg struct {
	contents []byte
	err      error
}
type webDAVDeleteMsg struct {
	name string
	err  error
}

var commandPlaceholderPattern = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

func newModel(s *store, data vaultData, value settings) model {
	return model{store: s, data: data, settings: value}
}

func (m model) hasFormActions() bool {
	switch m.screen {
	case sessionFormScreen, groupFormScreen, commandFormScreen, commandGroupFormScreen, backupSettingsScreen, backupLabelScreen, webDAVSettingsScreen, languageSettingsScreen, changeVaultPasswordScreen, restorePasswordScreen, scriptFormScreen:
		return true
	default:
		return false
	}
}

func (m model) formRowCount() int {
	count := len(m.formValues)
	if m.hasFormActions() {
		count += 2
	}
	return count
}

func (m model) formSaveActionSelected() bool {
	return m.hasFormActions() && m.formField == len(m.formValues)
}

func (m model) formCancelActionSelected() bool {
	return m.hasFormActions() && m.formField == len(m.formValues)+1
}

func (m model) formPrimaryAction() string {
	switch m.screen {
	case backupLabelScreen:
		return m.tr("backup")
	case restorePasswordScreen:
		return m.tr("restore")
	default:
		return m.tr("save")
	}
}

func actionRows(primary, cancel string, selected int) string {
	var builder strings.Builder
	for index, action := range []string{primary, cancel} {
		prefix := "  "
		if index == selected {
			prefix = "> "
		}
		builder.WriteString(prefix + "[" + action + "]\n")
	}
	return builder.String()
}

func (m *model) returnToBackupSettings() {
	m.screen, m.formField = backupSettingsScreen, 4
	if len(m.backupFormDraft) != 0 {
		m.formValues, m.backupFormDraft = m.backupFormDraft, nil
		return
	}
	m.formValues = m.backupFormValues()
}

func (m model) activeCloudWebDAVConfig() webDAVConfig {
	if m.cloudWebDAVConfigSet {
		return m.cloudWebDAVConfig
	}
	return m.data.WebDAV
}

func (m model) cancelForm() (model, tea.Cmd) {
	switch m.screen {
	case restorePasswordScreen:
		m.formValues, m.restoreContents = nil, nil
		m.restoreLegacyNoPass, m.restoreLegacyPassword = false, false
		if m.restoreFromWebDAV {
			m.screen = webDAVBackupsScreen
		} else {
			m.returnToBackupSettings()
		}
		m.restoreFromWebDAV, m.message = false, ""
	case backupSettingsScreen, languageSettingsScreen, changeVaultPasswordScreen:
		m.screen, m.message = settingsScreen, ""
	case backupLabelScreen:
		m.screen, m.message, m.formField = backupSettingsScreen, "", 0
		m.formValues, m.manualBackupValues = m.manualBackupValues, nil
		if len(m.formValues) == 0 {
			m.formValues = m.backupFormValues()
		}
	case webDAVSettingsScreen:
		m.message = ""
		m.webDAVFormDraft = nil
		m.returnToBackupSettings()
	case commandArgumentsScreen:
		m.commandToRun, m.commandParameters = quickCommand{}, nil
		m.screen, m.message, m.editing = menuScreen, "", menuRow{}
	default:
		m.screen, m.message, m.editing = menuScreen, "", menuRow{}
		m.sessionFormValues = nil
	}
	return m, nil
}

func (m *model) confirmationDecision(key string) (confirm, cancel bool) {
	switch key {
	case "tab", "down", "right":
		m.confirmAction = 1
	case "shift+tab", "up", "left":
		m.confirmAction = 0
	case "enter":
		return m.confirmAction == 0, m.confirmAction == 1
	case "y":
		return true, false
	case "esc", "n":
		return false, true
	}
	return false, false
}

func (m model) Init() tea.Cmd { return tea.Batch(backupTick(), m.checkRemoteBackups()) }

func backupTick() tea.Cmd {
	return tea.Tick(time.Minute, func(time.Time) tea.Msg { return backupTickMsg{} })
}

func (m model) currentGroup() string {
	if len(m.groupStack) == 0 {
		return ""
	}
	return m.groupStack[len(m.groupStack)-1]
}

func (m model) currentCommandGroup() string {
	if len(m.commandGroupStack) == 0 {
		return ""
	}
	return m.commandGroupStack[len(m.commandGroupStack)-1]
}

func (m model) groupPath() string {
	if m.mode == commandMode {
		return m.commandGroupPath()
	}
	if len(m.groupStack) == 0 {
		return ""
	}
	names := []string{m.tr("connections")}
	for _, id := range m.groupStack {
		for _, value := range m.data.Groups {
			if value.ID == id {
				names = append(names, value.Name)
				break
			}
		}
	}
	return strings.Join(names, " / ")
}

func (m model) modeTabs() string {
	if m.mode == commandMode {
		return m.tr("shell") + "  [" + m.tr("quick_commands") + "]"
	}
	return "[" + m.tr("shell") + "]  " + m.tr("quick_commands")
}

func (m model) commandGroupPath() string {
	if len(m.commandGroupStack) == 0 {
		return ""
	}
	names := []string{m.tr("quick_commands")}
	for _, id := range m.commandGroupStack {
		for _, value := range m.data.CommandGroups {
			if value.ID == id {
				names = append(names, value.Name)
				break
			}
		}
	}
	return strings.Join(names, " / ")
}

func (m model) rows() []menuRow {
	if m.mode == commandMode {
		return m.commandRows()
	}
	parent := m.currentGroup()
	var rows []menuRow
	var groups []group
	for _, value := range m.data.Groups {
		if value.ParentID == parent {
			groups = append(groups, value)
		}
	}
	for _, value := range groups {
		rows = append(rows, menuRow{kind: groupRow, label: value.Name + "  >", id: value.ID})
	}
	var sessions []session
	for _, value := range m.data.Sessions {
		if value.GroupID == parent {
			sessions = append(sessions, value)
		}
	}
	for _, value := range sessions {
		endpoint := value.Host
		if value.User != "" {
			endpoint = value.User + "@" + endpoint
		}
		protocol := value.Protocol
		if protocol == "" {
			protocol = "ssh"
		}
		rows = append(rows, menuRow{kind: sessionRow, label: value.Name + "  [" + protocol + "] " + endpoint, id: value.ID})
	}
	rows = append(rows, menuRow{kind: actionRow, label: m.tr("add_session"), id: "add-session"})
	rows = append(rows, menuRow{kind: actionRow, label: m.tr("add_group"), id: "add-group"})
	if parent == "" {
		rows = append(rows, menuRow{kind: actionRow, label: m.tr("settings"), id: "settings"})
	}
	return numberManagedRows(rows)
}

func (m model) commandRows() []menuRow {
	parent := m.currentCommandGroup()
	var rows []menuRow
	for _, value := range m.data.CommandGroups {
		if value.ParentID == parent {
			rows = append(rows, menuRow{kind: commandGroupRow, label: value.Name + "  >", id: value.ID})
		}
	}
	for _, value := range m.data.Commands {
		if value.GroupID == parent {
			prefix := ""
			if !value.runsOnCurrentPlatform() {
				prefix = "[x] "
			}
			rows = append(rows, menuRow{kind: commandRow, label: prefix + value.Name + "  " + value.Command, id: value.ID})
		}
	}
	rows = append(rows, menuRow{kind: actionRow, label: m.tr("add_command"), id: "add-command"})
	rows = append(rows, menuRow{kind: actionRow, label: m.tr("add_command_group"), id: "add-command-group"})
	if parent == "" {
		rows = append(rows, menuRow{kind: actionRow, label: m.tr("settings"), id: "settings"})
	}
	return numberManagedRows(rows)
}

func numberManagedRows(rows []menuRow) []menuRow {
	number := 1
	for index := range rows {
		if !isManagedRow(rows[index].kind) {
			continue
		}
		if number <= 10 {
			rows[index].label = fmt.Sprintf("[%d] %s", number, rows[index].label)
		}
		number++
	}
	return rows
}

func numberedRow(rows []menuRow, key string) (menuRow, bool) {
	var wanted int
	switch key {
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		wanted = int(key[0] - '0')
	case "0":
		wanted = 10
	default:
		return menuRow{}, false
	}
	number := 0
	for _, row := range rows {
		if !isManagedRow(row.kind) {
			continue
		}
		number++
		if number == wanted {
			return row, true
		}
	}
	return menuRow{}, false
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch value := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = value.Width, value.Height
	case backupTickMsg:
		previous := m.settings.LastBackupAt
		updated, err := m.store.backupIfDue(m.settings, m.data.WebDAV, m.data.BackupPassword)
		m.settings = updated
		if err != nil {
			m.message = m.tr("automatic_backup_failed") + err.Error()
		} else if updated.LastBackupAt != "" && updated.LastBackupAt != previous {
			m.message = "Backup saved."
		}
		return m, backupTick()
	case remoteSyncMsg:
		if value.err != nil {
			m.message = "WebDAV sync failed: " + value.err.Error()
		} else if value.pulled > 0 {
			m.message = fmt.Sprintf("Downloaded %d newer WebDAV backup(s).", value.pulled)
		}
	case connectedMsg:
		if value.ran {
			return m, tea.Quit
		}
		if value.err != nil {
			m.message = "Connection ended: " + value.err.Error()
		}
	case commandEndedMsg:
		if value.ran {
			return m, tea.Quit
		}
		if value.err != nil {
			m.message = m.tr("command_ended") + value.err.Error()
		}
	case commandPlatformMismatchMsg:
		m.message = fmt.Sprintf(m.tr("command_platform_mismatch"), platformName(value.target), platformName(value.current))
	case webDAVTestMsg:
		if value.err != nil {
			m.message = m.tr("webdav_test_failed") + value.err.Error()
		} else {
			m.message = m.tr("webdav_test_succeeded")
		}
	case webDAVBackupsMsg:
		if value.err != nil {
			m.message = m.tr("webdav_backup_list_failed") + value.err.Error()
		} else {
			m.cloudBackups, m.cursor = value.backups, 0
		}
	case webDAVRestoreMsg:
		if value.err != nil {
			m.message, m.screen = m.tr("webdav_restore_failed")+value.err.Error(), webDAVBackupsScreen
		} else if file, _, err := parseVaultFile(value.contents); err != nil {
			m.message, m.screen = m.tr("webdav_restore_failed")+err.Error(), webDAVBackupsScreen
		} else {
			m.restoreContents, m.restoreFromWebDAV = value.contents, true
			m.restoreLegacyNoPass = !file.Backup && !file.Password
			m.restoreLegacyPassword = !file.Backup && file.Password
			m.screen, m.formField, m.formValues, m.message = restorePasswordScreen, 0, []string{""}, ""
		}
	case webDAVDeleteMsg:
		if value.err != nil {
			m.message = "Delete failed: " + value.err.Error()
			break
		}
		for index, backup := range m.cloudBackups {
			if backup.Name == value.name {
				m.cloudBackups = append(m.cloudBackups[:index], m.cloudBackups[index+1:]...)
				break
			}
		}
		if m.cursor >= len(m.cloudBackups) && m.cursor > 0 {
			m.cursor--
		}
		m.message = "Backup deleted."
	case scriptEditedMsg:
		if value.err != nil {
			m.message = "Script editor failed: " + value.err.Error()
		} else {
			m.formValues[2], m.message = value.content, ""
		}
	case tea.KeyMsg:
		switch m.screen {
		case menuScreen:
			return m.updateMenu(value)
		case sessionFormScreen, groupFormScreen, commandFormScreen, commandGroupFormScreen, commandArgumentsScreen, backupSettingsScreen, backupLabelScreen, webDAVSettingsScreen, languageSettingsScreen, changeVaultPasswordScreen, restorePasswordScreen:
			return m.updateForm(value)
		case settingsScreen:
			return m.updateSettings(value)
		case confirmScreen:
			return m.updateConfirm(value)
		case restoreConfirmScreen:
			return m.updateRestoreConfirm(value)
		case scriptPickerScreen:
			return m.updateScriptPicker(value)
		case scriptFormScreen:
			return m.updateScriptForm(value)
		case webDAVBackupsScreen:
			return m.updateWebDAVBackups(value)
		case webDAVRestoreConfirmScreen:
			return m.updateWebDAVRestoreConfirm(value)
		case webDAVDeleteConfirmScreen:
			return m.updateWebDAVDeleteConfirm(value)
		}
	}
	return m, nil
}

func (m model) updateMenu(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	rows := m.rows()
	if row, found := numberedRow(rows, key.String()); found {
		return m.activateMenuRow(row)
	}
	switch key.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "left", "right":
		if len(m.groupStack) != 0 || len(m.commandGroupStack) != 0 {
			return m, nil
		}
		if key.String() == "left" {
			m.mode = shellMode
		} else {
			m.mode = commandMode
		}
		m.cursor, m.message = 0, ""
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(rows)-1 {
			m.cursor++
		}
	case "shift+up", "shift+down":
		if len(rows) == 0 || !isManagedRow(rows[m.cursor].kind) {
			return m, nil
		}
		direction := -1
		if key.String() == "shift+down" {
			direction = 1
		}
		moved, err := m.moveRow(rows[m.cursor], direction)
		if err != nil {
			m.message = "Save failed: " + err.Error()
		} else if moved {
			m.cursor += direction
		}
	case "esc", "backspace":
		if m.mode == commandMode {
			if len(m.commandGroupStack) == 0 {
				return m, tea.Quit
			}
			m.commandGroupStack = m.commandGroupStack[:len(m.commandGroupStack)-1]
			m.cursor = 0
			return m, nil
		}
		if len(m.groupStack) == 0 {
			return m, tea.Quit
		}
		m.groupStack = m.groupStack[:len(m.groupStack)-1]
		m.cursor = 0
	case "d", "delete":
		if len(rows) > 0 && isManagedRow(rows[m.cursor].kind) {
			m.pending, m.screen, m.confirmAction = rows[m.cursor], confirmScreen, 0
		}
	case "e":
		if len(rows) > 0 && isManagedRow(rows[m.cursor].kind) {
			m.openEdit(rows[m.cursor])
		}
	case "enter":
		if len(rows) == 0 {
			return m, nil
		}
		return m.activateMenuRow(rows[m.cursor])
	}
	return m, nil
}

func (m model) activateMenuRow(row menuRow) (tea.Model, tea.Cmd) {
	switch row.kind {
	case groupRow:
		m.groupStack = append(m.groupStack, row.id)
		m.cursor = 0
	case sessionRow:
		return m, m.connect(row.id)
	case commandGroupRow:
		m.commandGroupStack = append(m.commandGroupStack, row.id)
		m.cursor = 0
	case commandRow:
		return m, m.startCommand(row.id)
	case actionRow:
		switch row.id {
		case "add-session":
			m.editing = menuRow{}
			m.screen, m.formField, m.formValues = sessionFormScreen, 0, []string{"", "ssh", "", "", "22", "", ""}
		case "add-group":
			m.editing = menuRow{}
			m.screen, m.formField, m.formValues = groupFormScreen, 0, []string{""}
		case "add-command":
			m.editing = menuRow{}
			m.screen, m.formField, m.formValues = commandFormScreen, 0, []string{"", ""}
		case "add-command-group":
			m.editing = menuRow{}
			m.screen, m.formField, m.formValues = commandGroupFormScreen, 0, []string{""}
		case "settings":
			m.screen, m.cursor = settingsScreen, 0
		}
	}
	return m, nil
}

func isManagedRow(kind rowKind) bool {
	return kind == groupRow || kind == sessionRow || kind == commandGroupRow || kind == commandRow
}

func (m model) settingsRows() []menuRow {
	return []menuRow{{kind: actionRow, label: m.tr("backup_restore"), id: "backup"}, {kind: actionRow, label: m.tr("change_vault_password"), id: "change-vault-password"}, {kind: actionRow, label: m.tr("language_settings"), id: "language"}}
}

func (m model) settingsView() string {
	var builder strings.Builder
	builder.WriteString("iShell\n\n" + m.tr("settings") + "\n\n")
	for index, row := range m.settingsRows() {
		prefix := "  "
		if index == m.cursor {
			prefix = "> "
		}
		builder.WriteString(prefix + row.label + "\n")
	}
	builder.WriteString("\n" + m.tr("settings_help"))
	return builder.String()
}

func (m model) updateSettings(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	rows := m.settingsRows()
	switch key.String() {
	case "esc", "backspace", "ctrl+c":
		m.screen = menuScreen
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(rows)-1 {
			m.cursor++
		}
	case "enter":
		if rows[m.cursor].id == "backup" {
			m.screen, m.formField = backupSettingsScreen, 0
			m.formValues = m.backupFormValues()
			return m, m.checkRemoteBackups()
		}
		if rows[m.cursor].id == "change-vault-password" {
			m.screen, m.formField, m.formValues = changeVaultPasswordScreen, 0, []string{"", "", ""}
			return m, nil
		}
		language := m.settings.Language
		if language == "" {
			language = "auto"
		}
		m.screen, m.formField, m.formValues = languageSettingsScreen, 0, []string{language}
	}
	return m, nil
}

func (m *model) openEdit(row menuRow) {
	m.editing, m.formField = row, 0
	if row.kind == commandGroupRow {
		for _, value := range m.data.CommandGroups {
			if value.ID == row.id {
				m.screen, m.formValues = commandGroupFormScreen, []string{value.Name}
				return
			}
		}
	}
	if row.kind == commandRow {
		for _, value := range m.data.Commands {
			if value.ID == row.id {
				m.screen, m.formValues = commandFormScreen, []string{value.Name, value.Command}
				return
			}
		}
	}
	if row.kind == groupRow {
		for _, value := range m.data.Groups {
			if value.ID == row.id {
				m.screen, m.formValues = groupFormScreen, []string{value.Name}
				return
			}
		}
	}
	for _, value := range m.data.Sessions {
		if value.ID != row.id {
			continue
		}
		protocol := value.Protocol
		if protocol == "" {
			protocol = "ssh"
		}
		port := value.Port
		if port == "" {
			if protocol == "telnet" {
				port = "23"
			} else {
				port = "22"
			}
		}
		m.screen, m.formValues = sessionFormScreen, []string{value.Name, protocol, value.Host, value.User, port, value.Password, value.InitScriptID}
		return
	}
}

func (m *model) moveRow(row menuRow, direction int) (bool, error) {
	moved := false
	switch row.kind {
	case groupRow:
		for index, value := range m.data.Groups {
			if value.ID != row.id {
				continue
			}
			for other := index + direction; other >= 0 && other < len(m.data.Groups); other += direction {
				if m.data.Groups[other].ParentID == value.ParentID {
					m.data.Groups[index], m.data.Groups[other] = m.data.Groups[other], m.data.Groups[index]
					moved = true
				}
				break
			}
			break
		}
	case sessionRow:
		for index, value := range m.data.Sessions {
			if value.ID != row.id {
				continue
			}
			for other := index + direction; other >= 0 && other < len(m.data.Sessions); other += direction {
				if m.data.Sessions[other].GroupID == value.GroupID {
					m.data.Sessions[index], m.data.Sessions[other] = m.data.Sessions[other], m.data.Sessions[index]
					moved = true
				}
				break
			}
			break
		}
	case commandGroupRow:
		for index, value := range m.data.CommandGroups {
			if value.ID != row.id {
				continue
			}
			for other := index + direction; other >= 0 && other < len(m.data.CommandGroups); other += direction {
				if m.data.CommandGroups[other].ParentID == value.ParentID {
					m.data.CommandGroups[index], m.data.CommandGroups[other] = m.data.CommandGroups[other], m.data.CommandGroups[index]
					moved = true
				}
				break
			}
			break
		}
	case commandRow:
		for index, value := range m.data.Commands {
			if value.ID != row.id {
				continue
			}
			for other := index + direction; other >= 0 && other < len(m.data.Commands); other += direction {
				if m.data.Commands[other].GroupID == value.GroupID {
					m.data.Commands[index], m.data.Commands[other] = m.data.Commands[other], m.data.Commands[index]
					moved = true
				}
				break
			}
			break
		}
	}
	if !moved {
		return false, nil
	}
	return true, m.store.save(m.data)
}

func (m model) updateForm(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch key.String() {
	case "ctrl+c", "esc":
		cancelled, command := m.cancelForm()
		return cancelled, command
	case "ctrl+b":
		if m.screen != backupSettingsScreen {
			return m, nil
		}
		m.manualBackupValues = append([]string(nil), m.formValues...)
		m.screen, m.formField, m.formValues, m.message = backupLabelScreen, 0, []string{""}, ""
		return m, nil
	case "ctrl+r":
		if m.screen != backupSettingsScreen {
			return m, nil
		}
		m.restorePath = strings.TrimSpace(m.formValues[5])
		if m.restorePath == "" {
			m.message = "Enter a backup directory or vault.json path first."
			return m, nil
		}
		m.screen, m.confirmAction = restoreConfirmScreen, 0
		return m, nil
	case "tab", "down":
		if m.formField < m.formRowCount()-1 {
			m.formField++
			if m.screen == webDAVSettingsScreen {
				m.message = ""
			}
		}
	case "shift+tab", "up":
		if m.formField > 0 {
			m.formField--
			if m.screen == webDAVSettingsScreen {
				m.message = ""
			}
		}
	case "left", "right":
		if m.screen == sessionFormScreen && m.formField == 1 {
			if m.formValues[1] == "ssh" {
				m.formValues[1], m.formValues[4] = "telnet", "23"
			} else {
				m.formValues[1], m.formValues[4] = "ssh", "22"
			}
		} else if m.screen == languageSettingsScreen && m.formField == 0 {
			choices := supportedLanguageChoices()
			for index, language := range choices {
				if language == m.formValues[0] {
					m.formValues[0] = choices[(index+1)%len(choices)]
					break
				}
			}
		} else if m.screen == webDAVSettingsScreen && m.formField == 0 {
			if m.formValues[0] == "enabled" {
				m.formValues[0] = "disabled"
			} else {
				m.formValues[0] = "enabled"
			}
			m.message = ""
		}
	case "enter":
		if m.formCancelActionSelected() {
			cancelled, command := m.cancelForm()
			return cancelled, command
		}
		if m.formSaveActionSelected() {
			return m, m.submitForm()
		}
		if m.screen == backupSettingsScreen && m.formField == 4 {
			m.backupFormDraft = append([]string(nil), m.formValues...)
			m.openWebDAVSettings()
			return m, nil
		}
		if m.screen == sessionFormScreen && m.formField == 6 {
			m.sessionFormValues = append([]string(nil), m.formValues...)
			m.screen, m.cursor = scriptPickerScreen, 0
			return m, nil
		}
		if m.screen == webDAVSettingsScreen && m.formField == 5 {
			return m, m.testWebDAV()
		}
		if m.screen == webDAVSettingsScreen && m.formField == 6 {
			config := m.webDAVConfigFromForm()
			m.webDAVFormDraft = append([]string(nil), m.formValues...)
			m.cloudWebDAVConfig, m.cloudWebDAVConfigSet = config, true
			m.screen, m.cursor = webDAVBackupsScreen, 0
			return m, loadWebDAVBackups(config)
		}
		if m.formField < m.formRowCount()-1 {
			m.formField++
			return m, nil
		}
		return m, m.submitForm()
	case "backspace":
		if m.formField >= len(m.formValues) {
			return m, nil
		}
		if (m.screen == backupSettingsScreen && m.formField == 4) || (m.screen == webDAVSettingsScreen && m.formField >= 5) {
			return m, nil
		}
		value := m.formValues[m.formField]
		if len(value) > 0 {
			m.formValues[m.formField] = deleteLastRune(value)
		}
	default:
		if len(key.Runes) > 0 && key.Type == tea.KeyRunes {
			if m.formField >= len(m.formValues) {
				return m, nil
			}
			if (m.screen == sessionFormScreen && (m.formField == 1 || m.formField == 6)) || (m.screen == backupSettingsScreen && m.formField == 4) || (m.screen == webDAVSettingsScreen && (m.formField == 0 || m.formField >= 5)) || (m.screen == languageSettingsScreen && m.formField == 0) {
				return m, nil
			}
			m.formValues[m.formField] += removeNullCharacters(string(key.Runes))
			if m.screen == webDAVSettingsScreen {
				m.message = ""
			}
		}
	}
	return m, nil
}

func (m *model) submitForm() tea.Cmd {
	switch m.screen {
	case sessionFormScreen:
		name, host := strings.TrimSpace(m.formValues[0]), strings.TrimSpace(m.formValues[2])
		if name == "" || host == "" {
			m.message = "Name and host are required."
			return nil
		}
		parentID := m.currentGroup()
		if m.editing.id != "" {
			for _, value := range m.data.Sessions {
				if value.ID == m.editing.id {
					parentID = value.GroupID
					break
				}
			}
		}
		if m.nameInUse(parentID, name, m.editing.id) {
			m.message = m.tr("name_in_use")
			return nil
		}
		updated := session{ID: newID(), GroupID: parentID, Name: name, Protocol: m.formValues[1], Host: host, User: strings.TrimSpace(m.formValues[3]), Port: strings.TrimSpace(m.formValues[4]), Password: m.formValues[5], InitScriptID: m.formValues[6], Created: time.Now().UTC().Format(time.RFC3339)}
		if m.editing.id == "" {
			m.data.Sessions = append(m.data.Sessions, updated)
		} else {
			for index, value := range m.data.Sessions {
				if value.ID == m.editing.id {
					updated.ID, updated.GroupID, updated.Created = value.ID, value.GroupID, value.Created
					m.data.Sessions[index] = updated
					break
				}
			}
		}
		if err := m.store.save(m.data); err != nil {
			m.message = "Save failed: " + err.Error()
			return nil
		}
		m.message, m.screen, m.cursor, m.editing = m.tr("session_saved"), menuScreen, 0, menuRow{}
	case groupFormScreen:
		name := strings.TrimSpace(m.formValues[0])
		if name == "" {
			m.message = "A group name is required."
			return nil
		}
		parentID := m.currentGroup()
		if m.editing.id != "" {
			for _, value := range m.data.Groups {
				if value.ID == m.editing.id {
					parentID = value.ParentID
					break
				}
			}
		}
		if m.nameInUse(parentID, name, m.editing.id) {
			m.message = m.tr("name_in_use")
			return nil
		}
		if m.editing.id == "" {
			m.data.Groups = append(m.data.Groups, group{ID: newID(), ParentID: parentID, Name: name})
		} else {
			for index, value := range m.data.Groups {
				if value.ID == m.editing.id {
					m.data.Groups[index].Name = name
					break
				}
			}
		}
		if err := m.store.save(m.data); err != nil {
			m.message = "Save failed: " + err.Error()
			return nil
		}
		m.message, m.screen, m.cursor, m.editing = m.tr("group_saved"), menuScreen, 0, menuRow{}
	case commandGroupFormScreen:
		name := strings.TrimSpace(m.formValues[0])
		if name == "" {
			m.message = "A group name is required."
			return nil
		}
		parentID := m.currentCommandGroup()
		if m.editing.id != "" {
			for _, value := range m.data.CommandGroups {
				if value.ID == m.editing.id {
					parentID = value.ParentID
					break
				}
			}
		}
		if m.commandNameInUse(parentID, name, m.editing.id) {
			m.message = m.tr("name_in_use")
			return nil
		}
		if m.editing.id == "" {
			m.data.CommandGroups = append(m.data.CommandGroups, commandGroup{ID: newID(), ParentID: parentID, Name: name})
		} else {
			for index, value := range m.data.CommandGroups {
				if value.ID == m.editing.id {
					m.data.CommandGroups[index].Name = name
					break
				}
			}
		}
		if err := m.store.save(m.data); err != nil {
			m.message = "Save failed: " + err.Error()
			return nil
		}
		m.message, m.screen, m.cursor, m.editing = m.tr("command_group_saved"), menuScreen, 0, menuRow{}
	case commandFormScreen:
		name, command := strings.TrimSpace(m.formValues[0]), strings.TrimSpace(m.formValues[1])
		if name == "" || command == "" {
			m.message = "Name and command are required."
			return nil
		}
		groupID, platform := m.currentCommandGroup(), runtime.GOOS
		createdAt := time.Now().UTC().Format(time.RFC3339)
		if m.editing.id != "" {
			for _, value := range m.data.Commands {
				if value.ID == m.editing.id {
					groupID, platform, createdAt = value.GroupID, value.Platform, value.CreatedAt
					if platform == "" {
						platform = runtime.GOOS
					}
					break
				}
			}
		}
		if m.commandNameInUse(groupID, name, m.editing.id) {
			m.message = m.tr("name_in_use")
			return nil
		}
		updated := quickCommand{ID: newID(), GroupID: groupID, Name: name, Command: command, Platform: platform, CreatedAt: createdAt}
		if m.editing.id == "" {
			m.data.Commands = append(m.data.Commands, updated)
		} else {
			for index, value := range m.data.Commands {
				if value.ID == m.editing.id {
					updated.ID = value.ID
					m.data.Commands[index] = updated
					break
				}
			}
		}
		if err := m.store.save(m.data); err != nil {
			m.message = "Save failed: " + err.Error()
			return nil
		}
		m.message, m.screen, m.cursor, m.editing = m.tr("command_saved"), menuScreen, 0, menuRow{}
	case commandArgumentsScreen:
		commandLine := applyCommandParameters(m.commandToRun.Command, m.commandParameters, m.formValues)
		m.commandToRun, m.commandParameters = quickCommand{}, nil
		m.screen, m.cursor, m.formValues = menuScreen, 0, nil
		return m.executeCommandLine(commandLine)
	case backupSettingsScreen:
		if err := m.saveBackupSettings(); err != nil {
			m.message = "Save failed: " + err.Error()
			return nil
		}
		m.message, m.screen = m.tr("settings_saved"), settingsScreen
	case backupLabelScreen:
		label, err := validateBackupLabel(m.formValues[0])
		if err != nil {
			m.message = m.tr("backup_label_invalid") + err.Error()
			return nil
		}
		if err := m.saveBackupSettingsValues(m.manualBackupValues); err != nil {
			m.message = m.tr("save_failed") + err.Error()
			return nil
		}
		updated, err := m.store.backup(m.settings, m.data.WebDAV, m.data.BackupPassword, label)
		m.manualBackupValues = nil
		m.screen, m.formField = backupSettingsScreen, 0
		if err != nil {
			m.formValues = m.backupFormValues()
			m.message = m.tr("backup_failed") + err.Error()
			return nil
		}
		m.settings, m.message = updated, m.tr("backup_saved")
		m.formValues = m.backupFormValues()
	case changeVaultPasswordScreen:
		if m.formValues[1] != m.formValues[2] {
			m.message = m.tr("vault_password_mismatch")
			m.formValues[1], m.formValues[2] = "", ""
			return nil
		}
		if err := m.store.changeVaultPassword([]byte(m.formValues[0]), []byte(m.formValues[1])); err != nil {
			m.message = "Save failed: " + err.Error()
			m.formValues = []string{"", "", ""}
			return nil
		}
		m.message, m.screen, m.formValues = m.tr("vault_password_changed"), settingsScreen, nil
	case restorePasswordScreen:
		if m.restoreLegacyNoPass && m.formValues[0] != "" {
			m.message, m.formValues = m.tr("legacy_no_password"), []string{""}
			return nil
		}
		password := []byte(m.formValues[0])
		var (
			data vaultData
			err  error
		)
		data, err = m.store.restoreVaultContents(m.restoreContents, password)
		if err != nil {
			m.message, m.formValues = "Restore failed: "+err.Error(), []string{""}
			return nil
		}
		m.data, m.screen, m.cursor, m.message = data, menuScreen, 0, m.tr("restored")
		m.formValues, m.restoreContents, m.restoreFromWebDAV, m.restoreLegacyNoPass, m.restoreLegacyPassword = nil, nil, false, false, false
	case webDAVSettingsScreen:
		if err := m.saveWebDAVSettings(); err != nil {
			m.message = "Save failed: " + err.Error()
			return nil
		}
		m.message = m.tr("settings_saved")
		m.webDAVFormDraft = nil
		m.returnToBackupSettings()
	case languageSettingsScreen:
		language := m.formValues[0]
		if language != "auto" {
			if _, found := translations[language]; !found {
				m.message = m.tr("invalid_language")
				return nil
			}
		}
		if language == "" {
			m.message = m.tr("invalid_language")
			return nil
		}
		m.settings.Language = language
		if err := m.store.saveSettings(m.settings); err != nil {
			m.message = "Save failed: " + err.Error()
			return nil
		}
		m.message, m.screen = m.tr("settings_saved"), settingsScreen
	}
	return nil
}

func (m *model) saveBackupSettings() error {
	return m.saveBackupSettingsValues(m.formValues)
}

func (m *model) saveBackupSettingsValues(values []string) error {
	if len(values) < 6 {
		return errors.New("backup settings form is incomplete")
	}
	hours, err := strconv.Atoi(strings.TrimSpace(removeNullCharacters(values[1])))
	if err != nil || hours < 0 {
		return errors.New("backup interval must be a non-negative number of hours")
	}
	maximum, err := strconv.Atoi(strings.TrimSpace(removeNullCharacters(values[2])))
	if err != nil || maximum < 0 {
		return errors.New("maximum backup count must be a non-negative number")
	}
	previousSettings, previousPassword := m.settings, m.data.BackupPassword
	backupDir := normalizeBackupDirectory(values[0])
	if backupDir != m.settings.BackupDir {
		m.settings.LastBackupAt = ""
	}
	m.settings.BackupDir, m.settings.BackupHours, m.settings.BackupMax = backupDir, hours, maximum
	m.data.BackupPassword = values[3]
	passwordChanged := previousPassword != m.data.BackupPassword
	if passwordChanged {
		if err := m.store.save(m.data); err != nil {
			m.settings, m.data.BackupPassword = previousSettings, previousPassword
			return err
		}
	}
	if err := m.store.saveSettings(m.settings); err != nil {
		m.settings = previousSettings
		if passwordChanged {
			m.data.BackupPassword = previousPassword
			if rollbackErr := m.store.save(m.data); rollbackErr != nil {
				return fmt.Errorf("save backup settings: %w; rollback backup password: %v", err, rollbackErr)
			}
		}
		return err
	}
	return nil
}

func (m model) backupFormValues() []string {
	webDAVStatus := "disabled"
	if m.data.WebDAV.enabled() {
		webDAVStatus = "enabled"
	}
	return []string{m.settings.BackupDir, strconv.Itoa(m.settings.BackupHours), strconv.Itoa(m.settings.BackupMax), m.data.BackupPassword, m.tr(webDAVStatus), ""}
}

func (m *model) openWebDAVSettings() {
	enabled := "disabled"
	if m.data.WebDAV.enabled() {
		enabled = "enabled"
	}
	m.screen, m.formField = webDAVSettingsScreen, 0
	m.formValues = []string{enabled, m.data.WebDAV.URL, m.data.WebDAV.Path, m.data.WebDAV.Username, m.data.WebDAV.Password, m.tr("webdav_test"), m.tr("cloud_backups")}
}

func (m *model) saveWebDAVSettings() error {
	config := m.webDAVConfigFromForm()
	m.data.WebDAV = config
	return m.store.save(m.data)
}

func (m model) webDAVConfigFromForm() webDAVConfig {
	enabled := m.formValues[0] == "enabled"
	return webDAVConfig{Enabled: &enabled, URL: normalizeWebDAVURL(m.formValues[1]), Path: strings.TrimSpace(m.formValues[2]), Username: strings.TrimSpace(m.formValues[3]), Password: m.formValues[4]}
}

func (m model) nameInUse(parentID, name, ignoreID string) bool {
	for _, value := range m.data.Groups {
		if value.ParentID == parentID && value.ID != ignoreID && strings.EqualFold(value.Name, name) {
			return true
		}
	}
	for _, value := range m.data.Sessions {
		if value.GroupID == parentID && value.ID != ignoreID && strings.EqualFold(value.Name, name) {
			return true
		}
	}
	return false
}

func (m model) commandNameInUse(parentID, name, ignoreID string) bool {
	for _, value := range m.data.CommandGroups {
		if value.ParentID == parentID && value.ID != ignoreID && strings.EqualFold(value.Name, name) {
			return true
		}
	}
	for _, value := range m.data.Commands {
		if value.GroupID == parentID && value.ID != ignoreID && strings.EqualFold(value.Name, name) {
			return true
		}
	}
	return false
}

func (m model) connect(id string) tea.Cmd {
	for _, value := range m.data.Sessions {
		if value.ID != id {
			continue
		}
		protocol := value.Protocol
		if protocol == "" {
			protocol = "ssh"
		}
		if protocol == "telnet" {
			port := value.Port
			if port == "" {
				port = "23"
			}
			executable, err := os.Executable()
			if err != nil {
				return func() tea.Msg { return connectedMsg{err: fmt.Errorf("find ishell executable: %w", err)} }
			}
			command := exec.Command(executable, "telnet", value.Host, port, value.User)
			script, hasScript := m.initScript(value.InitScriptID)
			if value.Password == "" && !hasScript {
				return tea.ExecProcess(command, func(err error) tea.Msg { return connectedMsg{ran: true, err: err} })
			}
			server, err := startAskpassServer(sessionSecrets{Password: value.Password, Script: script.Content})
			if err != nil {
				return func() tea.Msg { return connectedMsg{err: fmt.Errorf("start password helper: %w", err)} }
			}
			command.Env = append(os.Environ(), askpassAddressEnv+"="+server.listener.Addr().String(), askpassTokenEnv+"="+server.token)
			return tea.ExecProcess(command, func(err error) tea.Msg { server.Close(); return connectedMsg{ran: true, err: err} })
		}
		args := []string{"-o", "StrictHostKeyChecking=accept-new", "-o", "ServerAliveInterval=60", "-o", "ServerAliveCountMax=3"}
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
		args = append(args, target)
		if hasScript {
			args = append(args, remoteInitCommand(script))
		}
		command := exec.Command("ssh", args...)
		if value.Password == "" {
			return tea.ExecProcess(command, func(err error) tea.Msg { return connectedMsg{ran: true, err: err} })
		}
		server, err := startAskpassServer(sessionSecrets{Password: value.Password})
		if err != nil {
			return func() tea.Msg { return connectedMsg{err: fmt.Errorf("start password helper: %w", err)} }
		}
		executable, err := os.Executable()
		if err != nil {
			server.Close()
			return func() tea.Msg { return connectedMsg{err: fmt.Errorf("find ishell executable: %w", err)} }
		}
		command.Env = append(os.Environ(),
			"SSH_ASKPASS="+executable,
			"SSH_ASKPASS_REQUIRE=force",
			"DISPLAY=ishell:0",
			askpassAddressEnv+"="+server.listener.Addr().String(),
			askpassTokenEnv+"="+server.token,
		)
		return tea.ExecProcess(command, func(err error) tea.Msg {
			server.Close()
			return connectedMsg{ran: true, err: err}
		})
	}
	return nil
}

func (m *model) startCommand(id string) tea.Cmd {
	for _, value := range m.data.Commands {
		if value.ID != id {
			continue
		}
		if !value.runsOnCurrentPlatform() {
			return func() tea.Msg {
				return commandPlatformMismatchMsg{target: value.Platform, current: runtime.GOOS}
			}
		}
		commandLine := strings.TrimSpace(value.Command)
		if commandLine == "" {
			return func() tea.Msg { return commandEndedMsg{err: errors.New("command is empty")} }
		}
		parameters := commandPlaceholderNames(commandLine)
		if len(parameters) != 0 {
			m.commandToRun, m.commandParameters = value, parameters
			m.screen, m.formField, m.formValues = commandArgumentsScreen, 0, make([]string, len(parameters))
			return nil
		}
		return m.executeCommandLine(commandLine)
	}
	return nil
}

func (c quickCommand) runsOnCurrentPlatform() bool {
	return c.Platform == runtime.GOOS
}

func platformName(platform string) string {
	switch platform {
	case "darwin":
		return "macOS"
	case "linux":
		return "Linux"
	case "windows":
		return "Windows"
	case "":
		return "Unknown"
	default:
		return platform
	}
}

func (m model) executeCommandLine(commandLine string) tea.Cmd {
	return tea.ExecProcess(quickCommandProcess(commandLine), func(err error) tea.Msg {
		return commandEndedMsg{ran: true, err: err}
	})
}

func commandPlaceholderNames(commandLine string) []string {
	matches := commandPlaceholderPattern.FindAllStringSubmatch(commandLine, -1)
	seen := make(map[string]bool, len(matches))
	var names []string
	for _, match := range matches {
		name := strings.TrimSpace(match[1])
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

func applyCommandParameters(commandLine string, names, values []string) string {
	parameters := make(map[string]string, len(names))
	for index, name := range names {
		if index < len(values) {
			parameters[name] = values[index]
		}
	}
	return commandPlaceholderPattern.ReplaceAllStringFunc(commandLine, func(match string) string {
		name := strings.TrimSpace(commandPlaceholderPattern.FindStringSubmatch(match)[1])
		if value, found := parameters[name]; found {
			return value
		}
		return match
	})
}

func quickCommandProcess(commandLine string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		// PowerShell supports aliases such as ls. Use cmd for its && and || syntax.
		if strings.Contains(commandLine, "&&") || strings.Contains(commandLine, "||") {
			return exec.Command("cmd.exe", "/D", "/S", "/K", commandLine)
		}
		if powerShell, err := exec.LookPath("pwsh.exe"); err == nil {
			return exec.Command(powerShell, "-NoLogo", "-NoExit", "-Command", commandLine)
		}
		return exec.Command("powershell.exe", "-NoLogo", "-NoExit", "-Command", commandLine)
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	return exec.Command(shell, "-lc", commandLine)
}

func (m model) initScript(id string) (initScript, bool) {
	if id == "" {
		return initScript{}, false
	}
	for _, value := range m.data.Scripts {
		if value.ID == id {
			return value, true
		}
	}
	return initScript{}, false
}

func remoteInitCommand(script initScript) string {
	encoded := base64.StdEncoding.EncodeToString([]byte(script.Content))
	interpreter := script.Interpreter
	if interpreter != "bash" {
		interpreter = "sh"
	}
	body := "eval \"$(printf %s '" + encoded + "' | (base64 -d 2>/dev/null || base64 -D))\"; exec " + interpreter + " -i"
	return interpreter + " -lc " + posixQuote(body)
}

func posixQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

type connectedMsg struct {
	ran bool
	err error
}

func (m model) View() string {
	if m.screen != menuScreen {
		if m.screen == confirmScreen {
			return m.confirmView()
		}
		if m.screen == restoreConfirmScreen {
			return m.restoreConfirmView()
		}
		if m.screen == webDAVRestoreConfirmScreen {
			return m.webDAVRestoreConfirmView()
		}
		if m.screen == webDAVDeleteConfirmScreen {
			return m.webDAVDeleteConfirmView()
		}
		if m.screen == scriptPickerScreen {
			return m.scriptPickerView()
		}
		if m.screen == settingsScreen {
			return m.settingsView()
		}
		if m.screen == webDAVBackupsScreen {
			return m.webDAVBackupsView()
		}
		return m.formView()
	}
	var builder strings.Builder
	builder.WriteString("iShell v" + appVersion + "\n" + m.modeTabs() + "\n")
	if path := m.groupPath(); path != "" {
		builder.WriteString("\n" + path + "\n")
	}
	builder.WriteString("\n")
	for index, row := range m.rows() {
		prefix := "  "
		if index == m.cursor {
			prefix = "> "
		}
		if row.kind == actionRow {
			builder.WriteString("\n")
		}
		builder.WriteString(prefix + row.label + "\n")
	}
	if m.message != "" {
		builder.WriteString("\n" + m.message + "\n")
	}
	builder.WriteString("\n" + m.tr("menu_help"))
	return builder.String()
}

func (m model) formView() string {
	var title string
	var labels []string
	switch m.screen {
	case sessionFormScreen:
		title, labels = m.tr("add_session_title"), []string{m.tr("name"), m.tr("protocol"), m.tr("host"), m.tr("user"), m.tr("port"), m.tr("session_password"), m.tr("init_script")}
		if m.editing.id != "" {
			title = m.tr("edit_session_title")
		}
	case groupFormScreen:
		title, labels = m.tr("add_group_title"), []string{m.tr("name")}
		if m.editing.id != "" {
			title = m.tr("edit_group_title")
		}
	case commandFormScreen:
		title, labels = m.tr("add_command_title"), []string{m.tr("name"), m.tr("command")}
		if m.editing.id != "" {
			title = m.tr("edit_command_title")
		}
	case commandGroupFormScreen:
		title, labels = m.tr("add_command_group_title"), []string{m.tr("name")}
		if m.editing.id != "" {
			title = m.tr("edit_command_group_title")
		}
	case commandArgumentsScreen:
		title, labels = m.tr("command_parameters")+": "+m.commandToRun.Name, m.commandParameters
	case backupSettingsScreen:
		title, labels = m.tr("backup_restore"), []string{m.tr("backup_dir"), m.tr("backup_interval"), m.tr("backup_max"), m.tr("backup_password"), m.tr("webdav_settings"), m.tr("restore_source")}
	case backupLabelScreen:
		title, labels = m.backupLabelFormText()
	case changeVaultPasswordScreen:
		title, labels = m.tr("change_vault_password"), []string{m.tr("current_vault_password"), m.tr("new_vault_password"), m.tr("confirm_vault_password")}
	case restorePasswordScreen:
		title, labels = m.tr("restore_password_title"), []string{m.tr("restore_password")}
		if m.restoreLegacyNoPass {
			labels = []string{m.tr("legacy_no_password")}
		}
		if m.restoreLegacyPassword {
			title, labels = m.tr("legacy_vault_title"), []string{m.tr("legacy_vault_password")}
		}
	case webDAVSettingsScreen:
		title, labels = m.tr("webdav_settings"), []string{m.tr("webdav_enabled"), m.tr("webdav_url"), m.tr("webdav_path"), m.tr("webdav_user"), m.tr("webdav_password"), m.tr("webdav_test"), m.tr("cloud_backups")}
	case languageSettingsScreen:
		title, labels = m.tr("language_settings"), []string{m.tr("language")}
	case scriptFormScreen:
		title, labels = m.tr("new_script_title"), []string{m.tr("script_name"), m.tr("interpreter"), m.tr("script_content")}
		if m.scriptEditingID != "" {
			title = m.tr("edit_script_title")
		}
	}
	var builder strings.Builder
	builder.WriteString(title + "\n\n")
	maxLabelWidth := 0
	for _, label := range labels {
		if displayWidth(label) > maxLabelWidth {
			maxLabelWidth = displayWidth(label)
		}
	}
	for index, label := range labels {
		prefix := "  "
		if index == m.formField {
			prefix = "> "
		}
		value := m.formValues[index]
		if m.screen == sessionFormScreen && index == 5 {
			value = mask(value)
		}
		if m.screen == changeVaultPasswordScreen {
			value = mask(value)
		}
		if m.screen == sessionFormScreen && index == 6 {
			value = m.scriptName(value)
		}
		if m.screen == languageSettingsScreen && index == 0 {
			value = m.tr(value)
		}
		if m.screen == webDAVSettingsScreen && index == 0 {
			value = m.tr(value)
		}
		if m.screen == webDAVSettingsScreen && index == 4 {
			value = mask(value)
		}
		if m.screen == restorePasswordScreen && index == 0 && m.restoreLegacyPassword {
			value = mask(value)
		}
		if m.screen == scriptFormScreen && index == 2 {
			value = m.tr("edit_content") + fmt.Sprintf(" (%d bytes)", len(value))
		}
		builder.WriteString(fmt.Sprintf("%s%s: %s\n", prefix, padDisplay(label, maxLabelWidth), value))
	}
	if m.message != "" {
		builder.WriteString("\n" + m.message + "\n")
	}
	if m.hasFormActions() {
		builder.WriteString("\n" + actionRows(m.formPrimaryAction(), m.tr("cancel"), m.formField-len(m.formValues)))
	}
	if m.screen == backupSettingsScreen {
		builder.WriteString("\n" + m.tr("backup_help"))
	} else if m.screen == scriptFormScreen {
		builder.WriteString("\n" + m.tr("script_form_help"))
	} else {
		builder.WriteString("\n" + m.tr("form_help"))
	}
	return builder.String()
}

func (m model) backupLabelFormText() (string, []string) {
	return m.tr("backup_label_title"), []string{m.tr("backup_label_field")}
}

func (m model) scriptName(id string) string {
	if id == "" {
		return m.tr("none")
	}
	for _, value := range m.data.Scripts {
		if value.ID == id {
			return value.Name + " [" + value.Interpreter + "]"
		}
	}
	return m.tr("missing_script")
}

func (m model) scriptPickerRows() []menuRow {
	rows := []menuRow{{kind: actionRow, label: m.tr("none"), id: ""}, {kind: actionRow, label: m.tr("new_script"), id: "new-script"}}
	for _, value := range m.data.Scripts {
		rows = append(rows, menuRow{kind: scriptRow, label: value.Name + " [" + value.Interpreter + "]", id: value.ID})
	}
	return rows
}

func (m model) scriptPickerView() string {
	var builder strings.Builder
	builder.WriteString("iShell\n\n" + m.tr("select_script") + "\n\n")
	for index, row := range m.scriptPickerRows() {
		prefix := "  "
		if index == m.cursor {
			prefix = "> "
		}
		builder.WriteString(prefix + row.label + "\n")
	}
	builder.WriteString("\n" + m.tr("script_picker_help"))
	return builder.String()
}

func (m model) updateScriptPicker(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	rows := m.scriptPickerRows()
	switch key.String() {
	case "esc", "backspace":
		m.formValues, m.screen, m.cursor = m.sessionFormValues, sessionFormScreen, 0
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(rows)-1 {
			m.cursor++
		}
	case "e":
		if len(rows) > 0 && rows[m.cursor].kind == scriptRow {
			m.openScriptForm(rows[m.cursor].id, false)
		}
	case "enter":
		if len(rows) == 0 {
			return m, nil
		}
		row := rows[m.cursor]
		if row.id == "new-script" {
			m.openScriptForm("", true)
		} else if row.kind == scriptRow {
			m.formValues, m.screen, m.cursor = m.sessionFormValues, sessionFormScreen, 0
			m.formValues[6] = row.id
			m.formField = len(m.formValues)
		} else {
			m.formValues, m.screen, m.cursor = m.sessionFormValues, sessionFormScreen, 0
			m.formValues[6] = ""
			m.formField = len(m.formValues)
		}
	}
	return m, nil
}

func (m *model) openScriptForm(id string, returnToSession bool) {
	m.scriptEditingID, m.returnToSession, m.formField = id, returnToSession, 0
	if id == "" {
		m.screen, m.formValues = scriptFormScreen, []string{"", "sh", ""}
		return
	}
	for _, value := range m.data.Scripts {
		if value.ID == id {
			m.screen, m.formValues = scriptFormScreen, []string{value.Name, value.Interpreter, value.Content}
			return
		}
	}
}

func (m model) updateScriptForm(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch key.String() {
	case "esc", "ctrl+c":
		if m.returnToSession {
			m.formValues, m.screen = m.sessionFormValues, sessionFormScreen
			m.formField = 6
		} else {
			m.screen = scriptPickerScreen
		}
		m.scriptEditingID, m.returnToSession, m.message = "", false, ""
	case "tab", "down":
		if m.formField < m.formRowCount()-1 {
			m.formField++
		}
	case "shift+tab", "up":
		if m.formField > 0 {
			m.formField--
		}
	case "left", "right":
		if m.formField == 1 {
			if m.formValues[1] == "sh" {
				m.formValues[1] = "bash"
			} else {
				m.formValues[1] = "sh"
			}
		}
	case "enter":
		if m.formCancelActionSelected() {
			if m.returnToSession {
				m.formValues, m.screen, m.formField = m.sessionFormValues, sessionFormScreen, 6
			} else {
				m.screen = scriptPickerScreen
			}
			m.scriptEditingID, m.returnToSession, m.message = "", false, ""
			return m, nil
		}
		if m.formSaveActionSelected() {
			return m, m.submitScriptForm()
		}
		switch m.formField {
		case 0, 1:
			m.formField++
		case 2:
			return m, editScriptContent(m.formValues[2])
		}
	case "backspace":
		if m.formField < 2 {
			value := m.formValues[m.formField]
			if len(value) > 0 {
				m.formValues[m.formField] = deleteLastRune(value)
			}
		}
	default:
		if len(key.Runes) > 0 && key.Type == tea.KeyRunes && m.formField == 0 {
			m.formValues[0] += string(key.Runes)
		}
	}
	return m, nil
}

func deleteLastRune(value string) string {
	_, size := utf8.DecodeLastRuneInString(value)
	if size == 0 {
		return value
	}
	return value[:len(value)-size]
}

func (m *model) submitScriptForm() tea.Cmd {
	name := strings.TrimSpace(m.formValues[0])
	if name == "" {
		m.message = "A script name is required."
		return nil
	}
	interpreter := m.formValues[1]
	if interpreter != "sh" && interpreter != "bash" {
		m.message = "Choose sh or bash."
		return nil
	}
	updated := initScript{ID: newID(), Name: name, Interpreter: interpreter, Content: m.formValues[2]}
	if m.scriptEditingID == "" {
		m.data.Scripts = append(m.data.Scripts, updated)
	} else {
		for index, value := range m.data.Scripts {
			if value.ID == m.scriptEditingID {
				updated.ID = value.ID
				m.data.Scripts[index] = updated
				break
			}
		}
	}
	if err := m.store.save(m.data); err != nil {
		m.message = "Save failed: " + err.Error()
		return nil
	}
	if m.returnToSession {
		m.formValues, m.screen, m.cursor = m.sessionFormValues, sessionFormScreen, 0
		m.formValues[6] = updated.ID
		m.formField = len(m.formValues)
	} else {
		m.screen, m.cursor = scriptPickerScreen, 0
	}
	m.scriptEditingID, m.returnToSession, m.message = "", false, m.tr("script_saved")
	return nil
}

func editScriptContent(content string) tea.Cmd {
	file, err := os.CreateTemp("", "ishell-script-*")
	if err != nil {
		return func() tea.Msg { return scriptEditedMsg{err: err} }
	}
	path := file.Name()
	if err := file.Chmod(0600); err != nil {
		file.Close()
		os.Remove(path)
		return func() tea.Msg { return scriptEditedMsg{err: err} }
	}
	if _, err := file.WriteString(content); err != nil {
		file.Close()
		os.Remove(path)
		return func() tea.Msg { return scriptEditedMsg{err: err} }
	}
	if err := file.Close(); err != nil {
		os.Remove(path)
		return func() tea.Msg { return scriptEditedMsg{err: err} }
	}
	command := editorCommand(path)
	return tea.ExecProcess(command, func(runErr error) tea.Msg {
		edited, readErr := os.ReadFile(path)
		removeErr := os.Remove(path)
		if runErr != nil {
			return scriptEditedMsg{err: runErr}
		}
		if readErr != nil {
			return scriptEditedMsg{err: readErr}
		}
		if removeErr != nil {
			return scriptEditedMsg{err: removeErr}
		}
		return scriptEditedMsg{content: string(edited)}
	})
}

func editorCommand(path string) *exec.Cmd {
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		if runtime.GOOS == "windows" {
			editor = "notepad.exe"
		} else {
			editor = "vi"
		}
	}
	parts := strings.Fields(editor)
	return exec.Command(parts[0], append(parts[1:], path)...)
}

func (m model) confirmView() string {
	return "iShell\n\n" + m.pending.label + "\n\n" + m.tr("delete_confirm") + "\n\n" + actionRows(m.tr("delete"), m.tr("cancel"), m.confirmAction)
}

func (m model) restoreConfirmView() string {
	return "iShell\n\n" + m.tr("restore_confirm") + "\n" + m.restorePath + "\n\n" + actionRows(m.tr("restore"), m.tr("cancel"), m.confirmAction)
}

func (m model) updateRestoreConfirm(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	confirm, cancel := m.confirmationDecision(key.String())
	if cancel {
		m.returnToBackupSettings()
		return m, nil
	}
	if !confirm {
		return m, nil
	}
	contents, err := m.store.loadRestoreContents(m.restorePath)
	if err != nil {
		m.message = "Restore failed: " + err.Error()
		m.returnToBackupSettings()
		return m, nil
	}
	file, _, err := parseVaultFile(contents)
	if err != nil {
		m.message = "Restore failed: " + err.Error()
		m.returnToBackupSettings()
		return m, nil
	}
	m.restoreContents, m.restoreFromWebDAV = contents, false
	m.restoreLegacyNoPass = !file.Backup && !file.Password
	m.restoreLegacyPassword = !file.Backup && file.Password
	m.screen, m.formField, m.formValues, m.message = restorePasswordScreen, 0, []string{""}, ""
	return m, nil
}

func (m model) checkRemoteBackups() tea.Cmd {
	config, localDir, maximum := m.data.WebDAV, m.settings.BackupDir, m.settings.BackupMax
	if strings.TrimSpace(localDir) == "" && m.store != nil {
		localDir = m.store.dir
	}
	if !config.configured() || strings.TrimSpace(localDir) == "" {
		return nil
	}
	return func() tea.Msg {
		pulled, err := pullNewWebDAVArchives(config, localDir, maximum)
		return remoteSyncMsg{pulled: pulled, err: err}
	}
}

func (m model) testWebDAV() tea.Cmd {
	config := m.webDAVConfigFromForm()
	return func() tea.Msg { return webDAVTestMsg{err: testWebDAV(config)} }
}

func loadWebDAVBackups(config webDAVConfig) tea.Cmd {
	return func() tea.Msg {
		backups, err := listWebDAVArchives(config)
		return webDAVBackupsMsg{backups: backups, err: err}
	}
}

func (m model) webDAVBackupsView() string {
	var builder strings.Builder
	builder.WriteString(m.tr("cloud_backups") + "\n\n")
	if len(m.cloudBackups) == 0 {
		builder.WriteString(m.tr("no_cloud_backups") + "\n")
	}
	for index, backup := range m.cloudBackups {
		prefix := "  "
		if index == m.cursor {
			prefix = "> "
		}
		builder.WriteString(prefix + backup.Name + "\n")
	}
	if m.message != "" {
		builder.WriteString("\n" + m.message + "\n")
	}
	builder.WriteString("\n" + m.tr("cloud_backup_help"))
	return builder.String()
}

func (m model) updateWebDAVBackups(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch key.String() {
	case "esc", "backspace", "ctrl+c":
		m.screen, m.formField = webDAVSettingsScreen, 6
		if len(m.webDAVFormDraft) != 0 {
			m.formValues, m.webDAVFormDraft = m.webDAVFormDraft, nil
		} else {
			m.openWebDAVSettings()
			m.formField = 6
		}
		m.cloudWebDAVConfig, m.cloudWebDAVConfigSet = webDAVConfig{}, false
	case "up", "k":
		m.message = ""
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		m.message = ""
		if m.cursor < len(m.cloudBackups)-1 {
			m.cursor++
		}
	case "enter":
		if len(m.cloudBackups) > 0 {
			m.pendingCloudBackup, m.screen, m.confirmAction = m.cloudBackups[m.cursor], webDAVRestoreConfirmScreen, 0
		}
	case "d":
		if len(m.cloudBackups) == 0 {
			return m, nil
		}
		m.pendingCloudBackup, m.screen, m.confirmAction = m.cloudBackups[m.cursor], webDAVDeleteConfirmScreen, 0
	}
	return m, nil
}

func (m model) webDAVRestoreConfirmView() string {
	return m.tr("restore_confirm") + "\n" + m.pendingCloudBackup.Name + "\n\n" + actionRows(m.tr("restore"), m.tr("cancel"), m.confirmAction)
}

func (m model) webDAVDeleteConfirmView() string {
	return m.tr("delete_webdav_backup") + "\n" + m.pendingCloudBackup.Name + "\n\n" + actionRows(m.tr("delete"), m.tr("cancel"), m.confirmAction)
}

func (m model) updateWebDAVDeleteConfirm(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	confirm, cancel := m.confirmationDecision(key.String())
	if cancel {
		m.screen = webDAVBackupsScreen
		return m, nil
	}
	if confirm {
		config, name := m.activeCloudWebDAVConfig(), m.pendingCloudBackup.Name
		m.screen = webDAVBackupsScreen
		return m, func() tea.Msg { return webDAVDeleteMsg{name: name, err: deleteWebDAVArchive(config, name)} }
	}
	return m, nil
}

func (m model) updateWebDAVRestoreConfirm(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	confirm, cancel := m.confirmationDecision(key.String())
	if cancel {
		m.screen = webDAVBackupsScreen
		return m, nil
	}
	if confirm {
		config, name := m.activeCloudWebDAVConfig(), m.pendingCloudBackup.Name
		return m, func() tea.Msg {
			archive, err := downloadWebDAVArchive(config, name)
			if err != nil {
				return webDAVRestoreMsg{err: err}
			}
			contents, err := extractVaultArchive(archive)
			if err != nil {
				return webDAVRestoreMsg{err: err}
			}
			return webDAVRestoreMsg{contents: contents}
		}
	}
	return m, nil
}

func (m model) updateConfirm(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	confirm, cancel := m.confirmationDecision(key.String())
	if cancel {
		m.screen = menuScreen
		return m, nil
	}
	if !confirm {
		return m, nil
	}
	if m.pending.kind == groupRow && m.groupHasContent(m.pending.id) {
		m.message, m.screen = m.tr("delete_group_not_empty"), menuScreen
		return m, nil
	}
	if m.pending.kind == commandGroupRow && m.commandGroupHasContent(m.pending.id) {
		m.message, m.screen = m.tr("delete_command_group_not_empty"), menuScreen
		return m, nil
	}
	switch m.pending.kind {
	case groupRow:
		for index, value := range m.data.Groups {
			if value.ID == m.pending.id {
				m.data.Groups = append(m.data.Groups[:index], m.data.Groups[index+1:]...)
				break
			}
		}
	case sessionRow:
		for index, value := range m.data.Sessions {
			if value.ID == m.pending.id {
				m.data.Sessions = append(m.data.Sessions[:index], m.data.Sessions[index+1:]...)
				break
			}
		}
	case commandGroupRow:
		for index, value := range m.data.CommandGroups {
			if value.ID == m.pending.id {
				m.data.CommandGroups = append(m.data.CommandGroups[:index], m.data.CommandGroups[index+1:]...)
				break
			}
		}
	case commandRow:
		for index, value := range m.data.Commands {
			if value.ID == m.pending.id {
				m.data.Commands = append(m.data.Commands[:index], m.data.Commands[index+1:]...)
				break
			}
		}
	}
	if err := m.store.save(m.data); err != nil {
		m.message = "Save failed: " + err.Error()
	} else {
		m.message = m.tr("deleted")
	}
	m.screen, m.cursor = menuScreen, 0
	return m, nil
}

func (m model) groupHasContent(id string) bool {
	for _, value := range m.data.Groups {
		if value.ParentID == id {
			return true
		}
	}
	for _, value := range m.data.Sessions {
		if value.GroupID == id {
			return true
		}
	}
	return false
}

func (m model) commandGroupHasContent(id string) bool {
	for _, value := range m.data.CommandGroups {
		if value.ParentID == id {
			return true
		}
	}
	for _, value := range m.data.Commands {
		if value.GroupID == id {
			return true
		}
	}
	return false
}

func newID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}
