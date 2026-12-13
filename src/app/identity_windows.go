//go:build windows

package app

import "os/user"

func effectiveIdentity() string {
	if account, err := user.Current(); err == nil && account.Username != "" {
		return account.Username
	}
	return "unknown"
}
