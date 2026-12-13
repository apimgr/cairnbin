package app

import "github.com/apimgr/cairnbin/src/config"

func applyDetectedSMTP(cfg *config.Config, host string, port int) bool {
	if cfg == nil || host == "" || port < 1 || cfg.Server.Notifications.Email.SMTP.Host != "" {
		return false
	}
	cfg.Server.Notifications.Email.SMTP.Host = host
	cfg.Server.Notifications.Email.SMTP.Port = port
	cfg.Server.Notifications.Email.Enabled = true
	return true
}
