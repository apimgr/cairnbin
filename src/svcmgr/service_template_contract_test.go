package svcmgr

import (
	"strings"
	"testing"
)

func TestSysVTemplateUsesSeparateSupervisorPIDAndDropsPrivilegesInProcess(t *testing.T) {
	content := buildSysVScript("/usr/local/bin/cairnbin")
	for _, want := range []string{
		"PIDFILE=/var/run/apimgr-cairnbin.pid",
		"--pidfile $PIDFILE --exec $DAEMON",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("SysV template missing %q", want)
		}
	}
	for _, forbidden := range []string{"--chuid", "chown -R cairnbin:cairnbin $(dirname $PIDFILE)"} {
		if strings.Contains(content, forbidden) {
			t.Errorf("SysV template contains forbidden %q", forbidden)
		}
	}
}

func TestBSDTemplateUsesDaemonSupervisorAndPrestart(t *testing.T) {
	content := buildBSDRCScript("/usr/local/bin/cairnbin")
	for _, want := range []string{
		"pidfile=\"/var/run/apimgr-cairnbin.pid\"",
		"command=\"/usr/sbin/daemon\"",
		"command_args=\"-P ${pidfile} -r -f /usr/local/bin/cairnbin\"",
		"start_precmd=\"cairnbin_prestart\"",
		"install -d -m 0755 /var/run/apimgr/cairnbin /var/log/apimgr/cairnbin",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("BSD template missing %q", want)
		}
	}
}

func TestS6LogTemplateMatchesServiceContract(t *testing.T) {
	if got, want := buildS6LogRunScript(), "exec s6-log n10 s1000000 /var/log/apimgr/cairnbin"; !strings.Contains(got, want) {
		t.Errorf("s6 log template = %q; want it to contain %q", got, want)
	}
}
