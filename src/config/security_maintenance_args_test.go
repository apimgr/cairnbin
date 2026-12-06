package config_test

import (
	"reflect"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
)

func TestLoadSecurityMaintenanceArguments(t *testing.T) {
	cfg, err := config.Load([]string{"--maintenance", "security", "update", "sec_0123456789abcdef", "--status", "triaged"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Command.Maintenance != "security" || cfg.Command.MaintenanceArg != "update" {
		t.Fatalf("maintenance command = %q %q", cfg.Command.Maintenance, cfg.Command.MaintenanceArg)
	}
	want := []string{"sec_0123456789abcdef", "--status", "triaged"}
	if !reflect.DeepEqual(cfg.Command.MaintenanceArgs, want) {
		t.Fatalf("security arguments = %#v, want %#v", cfg.Command.MaintenanceArgs, want)
	}
}
