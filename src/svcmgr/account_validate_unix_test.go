//go:build !windows

package svcmgr

import (
	"os/user"
	"testing"
)

func TestValidateExistingServiceAccount(t *testing.T) {
	tests := []struct {
		name    string
		uid     string
		gid     string
		shell   string
		wantErr bool
	}{
		{name: "system nologin account", uid: "250", gid: "260", shell: "/usr/sbin/nologin"},
		{name: "system false account", uid: "1", gid: "1", shell: "/bin/false"},
		{name: "root account", uid: "0", gid: "0", shell: "/usr/sbin/nologin", wantErr: true},
		{name: "human uid", uid: "1000", gid: "1000", shell: "/usr/sbin/nologin", wantErr: true},
		{name: "human gid", uid: "250", gid: "1000", shell: "/usr/sbin/nologin", wantErr: true},
		{name: "login shell", uid: "250", gid: "260", shell: "/bin/sh", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			account := &user.User{Username: "cairnbin", Uid: tt.uid, Gid: tt.gid}
			if err := validateExistingServiceAccount(account, tt.shell); (err != nil) != tt.wantErr {
				t.Fatalf("validateExistingServiceAccount() error = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

func TestPasswdShell(t *testing.T) {
	contents := "root:x:0:0:root:/root:/bin/sh\ncairnbin:x:250:260:Cairnbin:/var/db/cairnbin:/usr/sbin/nologin\n"
	shell, ok := passwdShell(contents, "cairnbin")
	if !ok || shell != "/usr/sbin/nologin" {
		t.Fatalf("passwdShell() = (%q, %t), want (/usr/sbin/nologin, true)", shell, ok)
	}
	if _, ok := passwdShell(contents, "missing"); ok {
		t.Fatal("passwdShell() found a missing user")
	}
}
