package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func runInstall() {
	language := systemLanguage()
	if !confirm(language, translate(language, "install_confirm")) {
		return
	}
	path, err := installExecutable()
	if err != nil {
		fatal(err)
	}
	fmt.Printf(translate(language, "installed_at")+"\n", path)
	fmt.Printf(translate(language, "open_new_terminal")+"\n", filepath.Base(path))
}

func runUninstall() {
	language := systemLanguage()
	if !confirm(language, translate(language, "uninstall_confirm")) {
		return
	}
	status, err := uninstallExecutable()
	if err != nil {
		fatal(err)
	}
	fmt.Println(translate(language, status))
}

func confirmationPrompt(language, action string) string {
	return fmt.Sprintf(translate(language, "confirmation_prompt"), action)
}

func confirm(language, action string) bool {
	reader := bufio.NewReader(os.Stdin)
	fmt.Fprint(os.Stderr, confirmationPrompt(language, action))
	answer, err := reader.ReadString('\n')
	if err != nil || !strings.EqualFold(strings.TrimSpace(answer), "y") {
		fmt.Fprintln(os.Stderr, translate(language, "cancelled"))
		return false
	}
	return true
}
