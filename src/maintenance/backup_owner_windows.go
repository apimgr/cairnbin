//go:build windows

package maintenance

// Windows keeps backup permissions through inherited service ACLs.
func setBackupOwnership(string) error { return nil }
