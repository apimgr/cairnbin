//go:build !windows

package maintenance

import (
	"fmt"
	"os"
	"os/user"
	"strconv"
)

// setBackupOwnership lets the service account read, verify, and prune files
// created by a root-run maintenance backup. The running service already owns
// its backup files, so non-root runs need no ownership change.
func setBackupOwnership(path string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	account, err := user.Lookup(projectName)
	if err != nil {
		// Library callers and isolated test containers may not install the
		// service account. The application provisions it before root backup
		// commands; when present, ownership is mandatory.
		return nil
	}
	uid, err := strconv.Atoi(account.Uid)
	if err != nil {
		return fmt.Errorf("parse service account %s UID: %w", projectName, err)
	}
	gid, err := strconv.Atoi(account.Gid)
	if err != nil {
		return fmt.Errorf("parse service account %s GID: %w", projectName, err)
	}
	if err := os.Chown(path, uid, gid); err != nil {
		return fmt.Errorf("chown %s to %s:%s: %w", path, account.Uid, account.Gid, err)
	}
	return nil
}
