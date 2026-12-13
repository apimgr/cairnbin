//go:build !windows

package app

import (
	"os"
	"os/user"
	"strconv"
)

func effectiveIdentity() string {
	uid, gid := os.Geteuid(), os.Getegid()
	username, groupname := strconv.Itoa(uid), strconv.Itoa(gid)
	if account, err := user.LookupId(username); err == nil && account.Username != "" {
		username = account.Username
	}
	if group, err := user.LookupGroupId(groupname); err == nil && group.Name != "" {
		groupname = group.Name
	}
	return username + " " + groupname
}
