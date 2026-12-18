//go:build !windows

package svcmgr

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func validateExistingServiceAccount(account *user.User, shell string) error {
	uid, err := strconv.Atoi(account.Uid)
	if err != nil {
		return fmt.Errorf("service account %s has an invalid UID: %w", account.Username, err)
	}
	gid, err := strconv.Atoi(account.Gid)
	if err != nil {
		return fmt.Errorf("service account %s has an invalid GID: %w", account.Username, err)
	}
	if uid < 1 || uid > 999 || gid < 1 || gid > 999 {
		return fmt.Errorf("service account %s conflicts with an existing human account", account.Username)
	}
	switch filepath.Base(shell) {
	case "nologin", "false":
		return nil
	default:
		return fmt.Errorf("service account %s conflicts with an existing human account", account.Username)
	}
}

func serviceAccountShell(name string) (string, error) {
	if runtime.GOOS == "darwin" {
		output, err := exec.Command("dscl", ".", "-read", "/Users/"+name, "UserShell").Output()
		if err != nil {			return "", fmt.Errorf("read account shell: %w", err)
		}
		fields := strings.Fields(string(output))
		if len(fields) != 2 || fields[0] != "UserShell:" {
			return "", fmt.Errorf("account shell is missing or malformed")
		}
		return fields[1], nil
	}
	if output, err := exec.Command("getent", "passwd", name).Output(); err == nil {
		if shell, ok := passwdShell(string(output), name); ok {
			return shell, nil
		}
	}
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return "", fmt.Errorf("read passwd database: %w", err)
	}
	if shell, ok := passwdShell(string(data), name); ok {
		return shell, nil
	}
	return "", fmt.Errorf("account shell not found")
}

func passwdShell(contents, name string) (string, bool) {
	for _, line := range strings.Split(contents, "\n") {
		fields := strings.Split(line, ":")
		if len(fields) == 7 && fields[0] == name {
			return fields[6], true
		}
	}
	return "", false
}
