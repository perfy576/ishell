package main

import (
	"os"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

var translations = map[string]map[string]string{
	"en": {
		"quick_commands": "Quick Commands", "shell": "Shell", "add_command": "+ Add command", "add_command_group": "+ Add group", "command": "Command", "add_command_title": "Add command", "edit_command_title": "Edit command", "add_command_group_title": "Add command group", "edit_command_group_title": "Edit command group", "command_parameters": "Command parameters", "command_saved": "Command saved.", "command_group_saved": "Command group saved.", "command_ended": "Command ended: ", "command_platform_mismatch": "This command targets %s and cannot run on %s.", "connections": "Connections", "group": "Group", "add_session": "+ Add session", "add_group": "+ Add group", "settings": "Settings", "backup_restore": "Backup & Restore", "language_settings": "Language",
		"menu_help": "Enter select  |  Esc back/quit  |  j/k move  |  Shift+Up/Down reorder  |  e edit  |  d delete", "add_session_title": "Add session", "edit_session_title": "Edit session", "add_group_title": "Add group", "edit_group_title": "Edit group", "backup_title": "Backup settings",
		"name": "Name", "protocol": "Protocol (left/right)", "host": "Host or SSH alias", "user": "User (optional)", "port": "Port", "session_password": "Session password (optional)", "backup_dir": "Backup directory",
		"backup_interval": "Interval in hours (0 disables automatic backups)", "backup_max": "Maximum retained backups (0 keeps all)", "language": "Language (left/right)", "webdav_url": "WebDAV URL", "webdav_path": "WebDAV path", "webdav_user": "WebDAV username", "webdav_password": "WebDAV password", "restore_source": "Backup directory or vault.json",
		"init_script": "Initialization script (Enter to select)", "none": "None", "missing_script": "Missing script", "select_script": "Select initialization script", "new_script": "+ New script", "new_script_title": "New initialization script", "edit_script_title": "Edit initialization script", "script_name": "Script name", "interpreter": "Interpreter (left/right)", "script_content": "Script content", "edit_content": "Enter to edit", "save": "Save", "script_picker_help": "Enter select  |  e edit script  |  Esc back", "script_form_help": "Enter edits content or saves  |  Esc cancel", "webdav_settings": "WebDAV settings", "webdav_enabled": "Enabled (left/right)", "webdav_test": "Test configuration", "cloud_backups": "Cloud backups", "no_cloud_backups": "No cloud backups found.", "cloud_backup_help": "Enter restore  |  Esc back", "enabled": "Enabled", "disabled": "Disabled",
		"form_help": "Left/right choose protocol  |  Enter next/save  |  Esc cancel", "backup_help": "Ctrl+B backup now  |  Ctrl+R restore  |  Enter save  |  Esc cancel", "settings_help": "Enter select  |  Esc back", "restore_confirm": "Replace the current encrypted vault with this backup?", "restore_help": "Enter/y restore  |  Esc/n cancel", "restored": "Backup restored.", "auto": "Automatic (system)", "zh": "Chinese", "en": "English",
		"session_saved": "Session saved.", "group_saved": "Group saved.", "script_saved": "Script saved.", "settings_saved": "Settings saved.", "backup_saved": "Backup saved.", "name_in_use": "A session or group with this name already exists here.", "delete_confirm": "Delete this item? Enter/y confirms, Esc/n cancels.", "delete_group_not_empty": "Delete the group's sessions and subgroups first.", "deleted": "Deleted.",
		"vault_location": "iShell stores its encrypted vault in ", "set_vault_password": "Set a vault password (leave blank to use the system credential store): ", "unlock_vault": "Vault password: ",
	},
	"zh": {
		"quick_commands": "快捷命令", "shell": "终端会话", "add_command": "+ 添加命令", "add_command_group": "+ 添加分组", "command": "命令", "add_command_title": "添加命令", "edit_command_title": "编辑命令", "add_command_group_title": "添加命令分组", "edit_command_group_title": "编辑命令分组", "command_parameters": "命令参数", "command_saved": "命令已保存。", "command_group_saved": "命令分组已保存。", "command_ended": "命令已结束：", "command_platform_mismatch": "此命令仅可在 %s 上运行，当前系统为 %s。", "webdav_test": "测试配置", "cloud_backups": "云端备份", "no_cloud_backups": "未发现云端备份。", "cloud_backup_help": "Enter 恢复  |  Esc 返回",
		"connections": "连接列表", "group": "分组", "add_session": "+ 添加会话", "add_group": "+ 添加分组", "settings": "设置", "backup_restore": "备份与恢复", "language_settings": "语言",
		"menu_help": "Enter 选择  |  Esc 返回/退出  |  j/k 移动  |  Shift+上下 调序  |  e 编辑  |  d 删除", "add_session_title": "添加会话", "edit_session_title": "编辑会话", "add_group_title": "添加分组", "edit_group_title": "编辑分组", "backup_title": "备份设置",
		"name": "名称", "protocol": "协议（左右方向键选择）", "host": "主机或 SSH 别名", "user": "用户（可选）", "port": "端口", "session_password": "会话密码（可选）", "backup_dir": "备份目录",
		"backup_interval": "备份间隔（小时，0 表示关闭自动备份）", "backup_max": "最多保留备份数（0 表示全部保留）", "language": "语言（左右方向键选择）", "webdav_url": "WebDAV 地址", "webdav_path": "WebDAV 路径", "webdav_user": "WebDAV 用户名", "webdav_password": "WebDAV 密码", "restore_source": "备份目录或 vault.json",
		"init_script": "初始化脚本（Enter 选择）", "none": "未设置", "missing_script": "脚本不存在", "select_script": "选择初始化脚本", "new_script": "+ 新建脚本", "new_script_title": "新建初始化脚本", "edit_script_title": "编辑初始化脚本", "script_name": "脚本名称", "interpreter": "解释器（左右方向键选择）", "script_content": "脚本内容", "edit_content": "Enter 编辑内容", "save": "保存", "script_picker_help": "Enter 选择  |  e 编辑脚本  |  Esc 返回", "script_form_help": "Enter 编辑内容或保存  |  Esc 取消",
		"form_help": "左右方向键选择协议  |  Enter 下一项/保存  |  Esc 取消", "backup_help": "Ctrl+B 立即备份  |  Ctrl+R 恢复  |  Enter 保存  |  Esc 取消", "settings_help": "Enter 选择  |  Esc 返回", "restore_confirm": "确认用以下备份覆盖当前加密 vault？", "restore_help": "Enter/y 恢复  |  Esc/n 取消", "restored": "备份已恢复。", "auto": "自动（跟随系统）", "zh": "中文", "en": "English",
		"session_saved": "会话已保存。", "group_saved": "分组已保存。", "script_saved": "脚本已保存。", "settings_saved": "设置已保存。", "backup_saved": "备份已保存。", "name_in_use": "当前分组内已存在同名会话或分组。", "delete_confirm": "删除该项目？Enter/y 确认，Esc/n 取消。", "delete_group_not_empty": "请先删除该分组中的会话和子分组。", "deleted": "已删除。",
		"vault_location": "iShell 的加密数据目录：", "set_vault_password": "设置 vault 密码（留空则使用系统凭证存储）：", "unlock_vault": "Vault 密码：",
	},
}

var supplementalTranslations = map[string]map[string]string{
	"en": {
		"cancel":                         "Cancel",
		"backup":                         "Back up",
		"restore":                        "Restore",
		"delete":                         "Delete",
		"backup_label_title":             "Backup label",
		"backup_label_field":             "Label (empty uses manual)",
		"backup_label_invalid":           "Backup label is invalid: ",
		"backup_failed":                  "Backup failed: ",
		"save_failed":                    "Save failed: ",
		"automatic_backup_failed":        "Automatic backup failed: ",
		"webdav_test_failed":             "WebDAV test failed: ",
		"webdav_test_succeeded":          "WebDAV test succeeded.",
		"webdav_backup_list_failed":      "WebDAV backup list failed: ",
		"webdav_restore_failed":          "WebDAV restore failed: ",
		"restore_password_title":         "Unlock backup",
		"restore_password":               "Backup password",
		"restore_source":                 "Backup zip or vault.json",
		"delete_command_group_not_empty": "Delete the command group's commands and subgroups first.",
		"set_vault_password":             "Set a vault password (leave blank to store a local vault key): ",
		"clear_locked_vault":             "Clear all iShell data, including backups, and create a new vault",
		"migrate_vault_password":         "Set a vault password to migrate the legacy vault: ",
		"cloud_backup_help":              "Enter restore  |  d delete  |  Esc back",
		"backup_password":                "Backup password",
		"legacy_no_password":             "Legacy no-password backup: leave empty to use the original system credential",
		"legacy_vault_title":             "Unlock legacy backup",
		"legacy_vault_password":          "Legacy vault password",
		"delete_webdav_backup":           "Delete this remote backup?",
		"delete_help":                    "Enter/y delete  |  Esc/n cancel",
		"change_vault_password":          "Change vault password",
		"current_vault_password":         "Current vault password",
		"new_vault_password":             "New vault password (empty stores a local vault key)",
		"confirm_vault_password":         "Confirm new vault password",
		"vault_password_mismatch":        "New vault passwords do not match.",
		"vault_password_changed":         "Vault password changed.",
		"confirmation_prompt":            "%s? [y/N] ",
		"cancelled":                      "Cancelled.",
		"ssh_key_changed":                "SSH host key changed for %s.\nNew fingerprint: %s\nVerify it with the server administrator or console. Replace the saved key and reconnect",
		"ssh_key_failed":                 "Could not update the SSH host key: ",
		"install_confirm":                "Install iShell to your user PATH",
		"installed_at":                   "iShell installed at %s",
		"open_new_terminal":              "Open a new terminal and run %s.",
		"uninstall_confirm":              "Remove iShell from your user PATH",
		"uninstall_scheduled":            "iShell was removed from your user PATH. The installed executable will be deleted after this process exits.",
		"uninstalled":                    "iShell was removed from your user PATH.",
		"already_up_to_date":             "iShell is already up to date (v%s).",
		"update_confirm":                 "Update iShell from v%s to %s",
		"update_pending":                 "Update downloaded. Run ishell break to disconnect active sessions; the selected executable will be replaced once they exit.",
		"updated_restart":                "iShell updated. Restart it to use the new version.",
		"backup_skipped":                 "Backup skipped: ",
		"vault_unlock_failed":            "Could not unlock vault: ",
		"clear_data_failed":              "Could not clear iShell data: ",
		"invalid_language":               "Invalid language.",
	},
	"zh": {
		"cancel":                         "\u53d6\u6d88",
		"backup":                         "\u5907\u4efd",
		"restore":                        "\u6062\u590d",
		"delete":                         "\u5220\u9664",
		"backup_label_title":             "\u5907\u4efd\u6807\u8bb0",
		"backup_label_field":             "\u6807\u8bb0\uff08\u7559\u7a7a\u4f7f\u7528 manual\uff09",
		"backup_label_invalid":           "\u5907\u4efd\u6807\u8bb0\u65e0\u6548\uff1a",
		"backup_failed":                  "\u5907\u4efd\u5931\u8d25\uff1a",
		"save_failed":                    "\u4fdd\u5b58\u5931\u8d25\uff1a",
		"automatic_backup_failed":        "\u81ea\u52a8\u5907\u4efd\u5931\u8d25\uff1a",
		"webdav_test_failed":             "WebDAV \u6d4b\u8bd5\u5931\u8d25\uff1a",
		"webdav_test_succeeded":          "WebDAV \u6d4b\u8bd5\u6210\u529f\u3002",
		"webdav_backup_list_failed":      "WebDAV \u4e91\u7aef\u5907\u4efd\u5217\u8868\u5931\u8d25\uff1a",
		"webdav_restore_failed":          "WebDAV \u6062\u590d\u5931\u8d25\uff1a",
		"restore_password_title":         "\u89e3\u9501\u5907\u4efd",
		"restore_password":               "\u5907\u4efd\u5bc6\u7801",
		"restore_source":                 "\u5907\u4efd zip \u6216 vault.json",
		"delete_command_group_not_empty": "\u8bf7\u5148\u5220\u9664\u8be5\u5206\u7ec4\u4e2d\u7684\u5feb\u6377\u547d\u4ee4\u548c\u5b50\u5206\u7ec4\u3002",
		"set_vault_password":             "\u8bbe\u7f6e vault \u5bc6\u7801\uff08\u7559\u7a7a\u5219\u5c06\u5bc6\u94a5\u4fdd\u5b58\u5728\u672c\u5730\u6570\u636e\u76ee\u5f55\uff09\uff1a",
		"clear_locked_vault":             "\u6e05\u9664\u5168\u90e8 iShell \u6570\u636e\uff08\u5305\u542b\u5907\u4efd\uff09\u5e76\u521b\u5efa\u65b0 vault",
		"migrate_vault_password":         "\u8bbe\u7f6e vault \u5bc6\u7801\u4ee5\u8fc1\u79fb\u65e7 vault\uff1a",
		"cloud_backup_help":              "Enter \u6062\u590d  |  d \u5220\u9664  |  Esc \u8fd4\u56de",
		"backup_password":                "\u5907\u4efd\u5bc6\u7801",
		"legacy_no_password":             "\u65e7\u7248\u65e0\u5bc6\u7801\u5907\u4efd\uff1a\u7559\u7a7a\u4ee5\u4f7f\u7528\u539f\u7cfb\u7edf\u51ed\u8bc1",
		"legacy_vault_title":             "\u89e3\u9501\u65e7\u7248\u5907\u4efd",
		"legacy_vault_password":          "\u65e7 vault \u5bc6\u7801",
		"delete_webdav_backup":           "\u5220\u9664\u6b64\u8fdc\u7a0b\u5907\u4efd\uff1f",
		"delete_help":                    "Enter/y \u5220\u9664  |  Esc/n \u53d6\u6d88",
		"change_vault_password":          "\u4fee\u6539 vault \u5bc6\u7801",
		"current_vault_password":         "\u5f53\u524d vault \u5bc6\u7801",
		"new_vault_password":             "\u65b0 vault \u5bc6\u7801\uff08\u7559\u7a7a\u5219\u4f7f\u7528\u672c\u5730\u5bc6\u94a5\uff09",
		"confirm_vault_password":         "\u786e\u8ba4\u65b0 vault \u5bc6\u7801",
		"vault_password_mismatch":        "\u65b0 vault \u5bc6\u7801\u4e0d\u4e00\u81f4\u3002",
		"vault_password_changed":         "Vault \u5bc6\u7801\u5df2\u4fee\u6539\u3002",
		"confirmation_prompt":            "%s\uff1f[y/N] ",
		"cancelled":                      "\u5df2\u53d6\u6d88\u3002",
		"ssh_key_changed":                "SSH 主机 %s 的指纹已变更。\n新指纹为 %s\n请通过服务器控制台或管理员核对。确认替换旧指纹并重新连接吗",
		"ssh_key_failed":                 "更新 SSH 主机指纹失败：",
		"install_confirm":                "\u5c06 iShell \u5b89\u88c5\u5230\u5f53\u524d\u7528\u6237\u7684 PATH",
		"installed_at":                   "iShell \u5df2\u5b89\u88c5\u5230 %s",
		"open_new_terminal":              "\u6253\u5f00\u65b0\u7ec8\u7aef\u540e\u8fd0\u884c %s\u3002",
		"uninstall_confirm":              "\u4ece\u5f53\u524d\u7528\u6237\u7684 PATH \u4e2d\u79fb\u9664 iShell",
		"uninstall_scheduled":            "iShell \u5df2\u4ece\u7528\u6237 PATH \u4e2d\u79fb\u9664\u3002\u5f53\u524d\u8fdb\u7a0b\u9000\u51fa\u540e\uff0c\u5df2\u5b89\u88c5\u7684\u53ef\u6267\u884c\u6587\u4ef6\u5c06\u88ab\u5220\u9664\u3002",
		"uninstalled":                    "iShell \u5df2\u4ece\u7528\u6237 PATH \u4e2d\u79fb\u9664\u3002",
		"already_up_to_date":             "iShell \u5df2\u662f\u6700\u65b0\u7248\u672c\uff08v%s\uff09\u3002",
		"update_confirm":                 "\u5c06 iShell \u4ece v%s \u66f4\u65b0\u5230 %s",
		"update_pending":                 "\u5df2\u4e0b\u8f7d\u66f4\u65b0\u3002\u8fd0\u884c ishell break \u65ad\u5f00\u6d3b\u8dc3\u4f1a\u8bdd\uff1b\u9009\u5b9a\u7684\u53ef\u6267\u884c\u6587\u4ef6\u5c06\u5728\u5176\u9000\u51fa\u540e\u66ff\u6362\u3002",
		"updated_restart":                "iShell \u5df2\u66f4\u65b0\u3002\u91cd\u542f\u540e\u5373\u53ef\u4f7f\u7528\u65b0\u7248\u672c\u3002",
		"backup_skipped":                 "\u5df2\u8df3\u8fc7\u5907\u4efd\uff1a",
		"vault_unlock_failed":            "\u65e0\u6cd5\u89e3\u9501 vault\uff1a",
		"clear_data_failed":              "\u65e0\u6cd5\u6e05\u9664 iShell \u6570\u636e\uff1a",
		"invalid_language":               "\u65e0\u6548\u7684\u8bed\u8a00\u3002",
	},
}

var detectedSystemLanguage = sync.OnceValue(func() string {
	for _, locale := range []string{platformLocale(), os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG")} {
		if language := languageFromLocale(locale); language != "" {
			return language
		}
	}
	return "en"
})

func languageFromLocale(locale string) string {
	value := strings.ToLower(strings.TrimSpace(locale))
	if value == "" {
		return ""
	}
	value = strings.SplitN(value, ".", 2)[0]
	value = strings.ReplaceAll(value, "_", "-")
	language, _, _ := strings.Cut(value, "-")
	if _, found := translations[language]; found {
		return language
	}
	return ""
}

func supportedLanguageChoices() []string {
	choices := []string{"auto"}
	seen := map[string]bool{"auto": true}
	for _, language := range []string{"zh", "en"} {
		if _, found := translations[language]; found {
			choices, seen[language] = append(choices, language), true
		}
	}
	var additional []string
	for language := range translations {
		if !seen[language] {
			additional = append(additional, language)
		}
	}
	sort.Strings(additional)
	return append(choices, additional...)
}

func systemLanguage() string {
	return detectedSystemLanguage()
}

func (m model) language() string {
	if _, found := translations[m.settings.Language]; found {
		return m.settings.Language
	}
	return systemLanguage()
}

func (m model) tr(key string) string {
	return translate(m.language(), key)
}

func translate(language, key string) string {
	if value := supplementalTranslations[language][key]; value != "" {
		return value
	}
	if value := translations[language][key]; value != "" {
		return value
	}
	return translations["en"][key]
}

func displayWidth(value string) int {
	width := 0
	for _, r := range value {
		if (r >= 0x2e80 && r <= 0xa4cf) || (r >= 0xac00 && r <= 0xd7a3) || (r >= 0xf900 && r <= 0xfaff) || (r >= 0xff01 && r <= 0xff60) {
			width += 2
		} else {
			width++
		}
	}
	return width
}

func padDisplay(value string, width int) string {
	return value + strings.Repeat(" ", width-displayWidth(value))
}

func mask(value string) string {
	return strings.Repeat("*", utf8.RuneCountInString(value))
}
