package svcmgr

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/paths"
	"github.com/apimgr/cairnbin/src/pid"
)

// IsElevated reports whether the current process has root or administrator
// privileges on the current platform.
func IsElevated() bool { return isElevated() }

// WindowsServiceName returns the fixed service account name used by the
// Windows SCM integration.
func WindowsServiceName() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	return appName
}

// WindowsServiceInstalled reports whether the project service is registered.
func WindowsServiceInstalled() bool { return isWindowsServiceInstalled() }

const (
	appName     = "cairnbin"
	orgName     = "apimgr"
	serviceUser = "cairnbin"
	// launchdLabel is the reverse-DNS identifier for the macOS launchd plist.
	// PART 3 derives {plist_name} as io.github.{project_org}.{internal_name}.
	launchdLabel = "io.github." + orgName + "." + appName
)

var outputLanguage = "en"

const updateRestartMarkerName = ".update-restart"

// SetOutputLanguage selects the locale used by service-management output.
func SetOutputLanguage(lang string) {
	outputLanguage = i18n.GetLanguage(lang, "")
}

func outputText(key string, args ...interface{}) string {
	return i18n.TranslateFormat(outputLanguage, "cli."+key, i18n.Args(args...))
}

// reservedIDs is the set of system UID/GID values that must not be used for the
// service account. These cover well-known daemon UIDs on common Linux distros.
var reservedIDs = map[int]bool{}

func init() {
	// Reserve ranges 980-999 and 101-110 and 170-179 per spec.
	for i := 980; i <= 999; i++ {
		reservedIDs[i] = true
	}
	for i := 101; i <= 110; i++ {
		reservedIDs[i] = true
	}
	for i := 170; i <= 179; i++ {
		reservedIDs[i] = true
	}
	// Reserve 65534 (nobody/nogroup — universal nobody user) per spec.
	reservedIDs[65534] = true
}

// findAvailableSystemID scans from 899 down to 200 and returns the first UID/GID
// that is not reserved, not in /etc/passwd, and not in /etc/group (PART 23).
func findAvailableSystemID() (int, error) {
	for id := 899; id >= 200; id-- {
		if reservedIDs[id] {
			continue
		}
		// Check if UID is already in use.
		if _, err := user.LookupId(strconv.Itoa(id)); err == nil {
			continue
		}
		// Check if GID is already in use.
		if _, err := user.LookupGroupId(strconv.Itoa(id)); err == nil {
			continue
		}
		return id, nil
	}
	return 0, fmt.Errorf("no available system UID/GID in range 200-899")
}

// ok returns an emoji only when the terminal supports it and NO_COLOR is unset.
func ok() string {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return "[ok] "
	}
	return "✅ "
}

// ServiceType represents the type of service manager
type ServiceType int

const (
	ServiceUnknown ServiceType = iota
	ServiceSystemd
	ServiceOpenRC
	ServiceSysV
	ServiceRunit
	ServiceS6
	ServiceLaunchd
	ServiceWindows
	ServiceBSDRC
)

// DetectServiceManager detects the system's service manager
func DetectServiceManager() ServiceType {
	switch runtime.GOOS {
	case "linux":
		// Check for systemd
		if _, err := os.Stat("/run/systemd/system"); err == nil {
			return ServiceSystemd
		}
		if _, err := os.Stat("/sbin/openrc-run"); err == nil {
			if _, runErr := os.Stat("/run/openrc"); runErr == nil {
				return ServiceOpenRC
			}
		}
		if _, err := os.Stat("/etc/runit"); err == nil || lookPathExists("sv") {
			return ServiceRunit
		}
		if lookPathExists("s6-svc") && s6ScanProcessRunning() {
			return ServiceS6
		}
		// Check for SysVinit — /etc/init.d exists with update-rc.d or chkconfig
		if _, err := os.Stat("/etc/init.d"); err == nil {
			if _, err2 := exec.LookPath("update-rc.d"); err2 == nil {
				return ServiceSysV
			}
			if _, err2 := exec.LookPath("chkconfig"); err2 == nil {
				return ServiceSysV
			}
		}
		return ServiceUnknown

	case "darwin":
		return ServiceLaunchd

	case "windows":
		return ServiceWindows

	case "freebsd", "openbsd", "netbsd":
		return ServiceBSDRC

	default:
		return ServiceUnknown
	}
}

func lookPathExists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func s6ScanProcessRunning() bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if len(args) > 0 && filepath.Base(args[0]) == "s6-svscan" {
			return true
		}
	}
	return false
}

// fileExists reports whether path exists (of any type).
func fileExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// systemServicePaths returns the on-disk locations a system-wide service
// definition can occupy for the service managers this binary supports.
func systemServicePaths() []string {
	return []string{
		fmt.Sprintf("/etc/systemd/system/%s.service", appName),
		fmt.Sprintf("/Library/LaunchDaemons/%s.plist", launchdLabel),
		fmt.Sprintf("/usr/local/etc/rc.d/%s", appName),
		fmt.Sprintf("/etc/init.d/%s", appName),
		fmt.Sprintf("/etc/sv/%s", appName),
	}
}

// needsEscalationForService reports whether the current process must gain
// elevated privileges before it can manage the installed service (PART 5
// "How Binary Determines Escalation Need"). A system-wide service requires
// root/administrator; a user service, or no service at all, requires nothing.
func needsEscalationForService() bool {
	if runtime.GOOS == "windows" {
		return !isElevated() && isWindowsServiceInstalled()
	}
	for _, p := range systemServicePaths() {
		if fileExists(p) {
			return !isElevated()
		}
	}
	return false
}

// elevateServiceOp escalates privileges for a service lifecycle operation when
// a system-wide service is installed and the caller is unprivileged. A true
// first return value means the operation was fully handled (re-executed under
// the escalation tool) or refused, and the caller must return err immediately.
//
// PART 23: never prompt when escalation is impossible — report why instead.
func elevateServiceOp() (bool, error) {
	if !needsEscalationForService() {
		return false, nil
	}
	if canEscalate() {
		return true, execElevated()
	}
	return true, fmt.Errorf("managing the system-wide %s service requires administrator privileges; you do not have sudo/admin access — contact your system administrator", appName)
}

// userServiceAction performs a lifecycle action against the per-user service
// when no system service is being managed and a user unit exists. A true first
// return value means the action was handled by the user service.
func userServiceAction(action string) (bool, error) {
	if isElevated() {
		return false, nil
	}
	unitPath, supported := userServicePath()
	if !supported || !fileExists(unitPath) {
		return false, nil
	}

	if runtime.GOOS == "darwin" {
		switch action {
		case "start":
			return true, exec.Command("launchctl", "load", "-w", unitPath).Run()
		case "stop", "disable":
			return true, exec.Command("launchctl", "unload", "-w", unitPath).Run()
		default:
			if err := exec.Command("launchctl", "unload", "-w", unitPath).Run(); err != nil {
				return true, fmt.Errorf("failed to stop user service before restart: %w", err)
			}
			return true, exec.Command("launchctl", "load", "-w", unitPath).Run()
		}
	}

	if action == "disable" {
		return true, exec.Command("systemctl", "--user", "disable", "--now", appName).Run()
	}
	return true, exec.Command("systemctl", "--user", action, appName).Run()
}

// lifecycleGuard applies the PART 5 escalation matrix to a service lifecycle
// action (start/stop/restart/reload/disable). A true first return value means
// the action was already fully handled — by re-executing elevated, by the
// per-user service, or by refusing because escalation is impossible — and the
// caller must return err without touching the system service.
func lifecycleGuard(action string) (bool, error) {
	if handled, err := elevateServiceOp(); handled {
		return true, err
	}
	return userServiceAction(action)
}

// Install installs the service for the detected service manager, then enables
// and starts it (PART 23: --install installs, enables, and starts).
func Install() error {
	if !isPrivileged() {
		if canEscalate() {
			return execElevated()
		}
		// PART 23 Service Installation Logic: when a system service cannot be
		// installed, fall back to a user service (systemd --user, launchd agent).
		return installUserService()
	}
	if err := PrepareSystemServiceAccount(""); err != nil {
		return fmt.Errorf("prepare service account and directories: %w", err)
	}

	serviceType := DetectServiceManager()

	var err error
	switch serviceType {
	case ServiceSystemd:
		err = installSystemd()
	case ServiceOpenRC:
		err = installOpenRC()
	case ServiceSysV:
		err = installSysV()
	case ServiceRunit:
		err = installRunit()
	case ServiceS6:
		err = installS6()
	case ServiceLaunchd:
		err = installLaunchd()
	case ServiceWindows:
		err = installWindows()
	case ServiceBSDRC:
		err = installBSDRC()
	default:
		return fmt.Errorf("unsupported service manager")
	}
	if err != nil {
		return err
	}

	// PART 23: --install also starts the service after installing and enabling.
	if startErr := Start(); startErr != nil {
		fmt.Printf("%s\n", outputText("service_install_failed_start", "error", startErr.Error()))
		return nil
	}
	fmt.Printf("%s%s\n", ok(), outputText("service_started"))
	return nil
}

// userServicePath returns the path of the per-user service definition for the
// current platform, plus whether a user service is supported at all.
func userServicePath() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), true
	case "linux":
		if _, err := exec.LookPath("systemctl"); err != nil {
			return "", false
		}
		return filepath.Join(home, ".config", "systemd", "user", appName+".service"), true
	default:
		return "", false
	}
}

// installUserService installs, enables, and starts a per-user service when the
// caller cannot obtain root (PART 23 Service Installation Logic, branch "NO").
// The binary is run in place — nothing is copied into a system directory.
func installUserService() error {
	unitPath, supported := userServicePath()
	if !supported {
		return fmt.Errorf("installing a service requires root on this platform; re-run with sudo: sudo %s --service --install", appName)
	}

	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to resolve binary path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		return fmt.Errorf("failed to create user service directory: %w", err)
	}

	if runtime.GOOS == "darwin" {
		plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>%s</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
</dict>
</plist>
`, launchdLabel, exePath)
		if err := os.WriteFile(unitPath, []byte(plist), 0o644); err != nil {
			return fmt.Errorf("failed to write user agent: %w", err)
		}
		if err := exec.Command("launchctl", "load", "-w", unitPath).Run(); err != nil {
			return fmt.Errorf("failed to load user agent: %w", err)
		}
		fmt.Printf("%s%s\n", ok(), outputText("user_agent_installed", "path", unitPath))
		return nil
	}

	unit := fmt.Sprintf(`[Unit]
Description=%s service
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`, appName, exePath)
	if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("failed to write user unit: %w", err)
	}
	if err := exec.Command("systemctl", "--user", "daemon-reload").Run(); err != nil {
		return fmt.Errorf("failed to reload user systemd: %w", err)
	}
	if err := exec.Command("systemctl", "--user", "enable", "--now", appName).Run(); err != nil {
		return fmt.Errorf("failed to enable user service: %w", err)
	}
	fmt.Printf("%s%s\n", ok(), outputText("user_service_installed", "path", unitPath))
	return nil
}

// uninstallUserService removes a service previously installed by
// installUserService. It never touches config, data, or system directories.
func uninstallUserService() error {
	unitPath, supported := userServicePath()
	if !supported {
		return fmt.Errorf("uninstalling a system service requires root; re-run with sudo: sudo %s --service --uninstall", appName)
	}
	if _, err := os.Stat(unitPath); err != nil {
		return fmt.Errorf("uninstalling a system service requires root; re-run with sudo: sudo %s --service --uninstall", appName)
	}
	return uninstallUserServiceAt(unitPath, func() error {
		if runtime.GOOS == "darwin" {
			return exec.Command("launchctl", "unload", "-w", unitPath).Run()
		}
		return exec.Command("systemctl", "--user", "disable", "--now", appName).Run()
	}, func() error {
		if runtime.GOOS != "darwin" {
			return exec.Command("systemctl", "--user", "daemon-reload").Run()
		}
		return nil
	}, confirmDestructive, purgeData)
}

func uninstallUserServiceAt(unitPath string, stopAndDisable, reload func() error, confirm func() bool, purge func()) error {
	if _, err := os.Stat(unitPath); err != nil {
		return fmt.Errorf("user service not found: %w", err)
	}
	if !confirm() {
		fmt.Println(outputText("uninstall_cancelled"))
		return nil
	}
	if err := stopAndDisable(); err != nil {
		return fmt.Errorf("failed to stop user service: %w", err)
	}
	if err := os.Remove(unitPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove user service: %w", err)
	}
	if err := reload(); err != nil {
		return fmt.Errorf("failed to reload user service manager: %w", err)
	}
	purge()
	fmt.Printf("%s%s\n", ok(), outputText("user_service_uninstalled"))
	return nil
}

// Uninstall stops, disables, and removes the service, then deletes all data,
// configs, and the service user (PART 23 Service Uninstall Logic). A
// confirmation prompt guards the destructive step.
func Uninstall() error {
	if !isPrivileged() {
		if canEscalate() {
			return execElevated()
		}
		// A user-scope service can still be removed without escalation.
		return uninstallUserService()
	}

	if !confirmDestructive() {
		fmt.Println(outputText("uninstall_cancelled"))
		return nil
	}

	serviceType := DetectServiceManager()

	var err error
	switch serviceType {
	case ServiceSystemd:
		err = uninstallSystemd()
	case ServiceOpenRC:
		err = uninstallOpenRC()
	case ServiceSysV:
		err = uninstallSysV()
	case ServiceRunit:
		err = uninstallRunit()
	case ServiceS6:
		err = uninstallS6()
	case ServiceLaunchd:
		err = uninstallLaunchd()
	case ServiceWindows:
		err = uninstallWindows()
	case ServiceBSDRC:
		err = uninstallBSDRC()
	default:
		return fmt.Errorf("unsupported service manager")
	}
	if err != nil {
		return err
	}

	// PART 23: remove all data, configs, cache, logs, and the service user.
	purgeData()

	fmt.Println(outputText("service_uninstalled_manual", "path", GetBinaryPath()))
	return nil
}

// confirmDestructive prompts the operator before deleting all data and the
// service user. Returns true only on an explicit "y"/"yes" answer.
func confirmDestructive() bool {
	fmt.Print(outputText("confirm_uninstall_all"))
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil {
		return false
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

// purgeDirs returns the platform-correct directories removed during uninstall
// per PART 23: config, data, cache, log, and backup directories. Paths come
// from the paths package so BSD (/var/db, /usr/local/etc) and macOS layouts
// are honored instead of hardcoded Linux locations.
func purgeDirs() []string {
	return []string{
		paths.GetConfigDir(appName),
		paths.GetDataDir(appName),
		paths.GetCacheDir(appName),
		paths.GetLogsDir(appName),
		paths.GetBackupDir(appName),
	}
}

// purgeData removes the application config, data, cache, log, and backup
// directories, the PID file, and the dedicated service user/group (PART 23
// Service Uninstall Logic step 4-5). Removal failures are reported but do
// not abort the remaining cleanup.
func purgeData() {
	if runtime.GOOS == "windows" {
		base := fmt.Sprintf(`C:\ProgramData\%s\%s`, orgName, appName)
		if rmErr := os.RemoveAll(base); rmErr != nil && !os.IsNotExist(rmErr) {
			fmt.Printf("%s\n", outputText("service_warning", "error", rmErr.Error()))
		}
		return
	}
	accountCreated := serviceAccountWasCreated()

	for _, dir := range purgeDirs() {
		if rmErr := os.RemoveAll(dir); rmErr != nil && !os.IsNotExist(rmErr) {
			fmt.Printf("%s\n", outputText("service_warning", "error", rmErr.Error()))
		}
	}

	// PART 23: remove the PID file left behind by a previous run.
	if paths.PIDFilesSupported() {
		pidFile := paths.GetPIDFile(appName)
		if rmErr := os.Remove(pidFile); rmErr != nil && !os.IsNotExist(rmErr) {
			fmt.Printf("%s\n", outputText("service_warning", "error", rmErr.Error()))
		}
	}
	if rmErr := os.Remove(serviceAccountMarkerPath()); rmErr != nil && !os.IsNotExist(rmErr) {
		fmt.Printf("%s\n", outputText("service_warning", "error", rmErr.Error()))
	}

	if !accountCreated {
		return
	}
	// Remove only the account this server created; pre-existing system accounts
	// with the same name are reused and must survive uninstall.
	if runtime.GOOS == "darwin" {
		if err := exec.Command("dscl", ".", "-delete", "/Users/"+serviceUser).Run(); err != nil {
			fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
		}
		if err := exec.Command("dscl", ".", "-delete", "/Groups/"+serviceUser).Run(); err != nil {
			fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
		}
		return
	}
	if runtime.GOOS == "freebsd" || runtime.GOOS == "openbsd" || runtime.GOOS == "netbsd" || runtime.GOOS == "dragonfly" {
		if err := exec.Command("pw", "userdel", serviceUser).Run(); err != nil {
			fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
		}
		if err := exec.Command("pw", "groupdel", serviceUser).Run(); err != nil {
			fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
		}
		return
	}
	userDelete, groupDelete := linuxAccountRemovalCommands()
	if userDelete == "" || groupDelete == "" {
		fmt.Printf("%s\n", outputText("service_warning", "error", "no supported Linux account removal tools found"))
		return
	}
	if err := exec.Command(userDelete, serviceUser).Run(); err != nil {
		fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
	}
	if err := exec.Command(groupDelete, serviceUser).Run(); err != nil {
		fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
	}
}

func serviceAccountMarkerPath() string {
	return filepath.Join(filepath.Dir(paths.GetDataDir(appName)), "."+appName+"-service-account-created")
}

func markServiceAccountCreated(name string) error {
	marker := serviceAccountMarkerPath()
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		return fmt.Errorf("create service-account marker directory: %w", err)
	}
	if info, err := os.Lstat(marker); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink at service-account marker %s", marker)
	} else if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("inspect service-account marker: %w", err)
	}
	if err := os.WriteFile(marker, []byte(name+"\n"), 0o600); err != nil {
		return fmt.Errorf("write service-account marker: %w", err)
	}
	if err := os.Chmod(marker, 0o600); err != nil {
		return fmt.Errorf("secure service-account marker: %w", err)
	}
	return nil
}

func serviceAccountWasCreated() bool {
	content, err := os.ReadFile(serviceAccountMarkerPath())
	return err == nil && strings.TrimSpace(string(content)) == serviceUser
}

func linuxAccountRemovalCommands() (string, string) {
	userDelete, userErr := exec.LookPath("userdel")
	groupDelete, groupErr := exec.LookPath("groupdel")
	if userErr == nil && groupErr == nil {
		return userDelete, groupDelete
	}
	userDelete, userErr = exec.LookPath("deluser")
	groupDelete, groupErr = exec.LookPath("delgroup")
	if userErr == nil && groupErr == nil {
		return userDelete, groupDelete
	}
	return "", ""
}

// GetBinaryPath returns the path where the binary should be installed
func GetBinaryPath() string {
	switch runtime.GOOS {
	case "windows":
		return fmt.Sprintf(`C:\Program Files\%s\%s\%s.exe`, orgName, appName, appName)
	default:
		return fmt.Sprintf("/usr/local/bin/%s", appName)
	}
}

func ensureSystemdWritablePaths(paths []string) error {
	for _, dir := range paths {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	return nil
}

// installSystemd creates the systemd service file (PART 24 compliant).
// The binary starts as root, binds ports, then drops privileges to the service
// user itself — no User= directive needed in the unit file.
func installSystemd() error {
	binaryPath := GetBinaryPath()
	writablePaths := []string{
		fmt.Sprintf("/etc/%s/%s", orgName, appName),
		fmt.Sprintf("/var/lib/%s/%s", orgName, appName),
		fmt.Sprintf("/var/cache/%s/%s", orgName, appName),
		fmt.Sprintf("/var/log/%s/%s", orgName, appName),
	}
	if err := ensureSystemdWritablePaths(writablePaths); err != nil {
		return fmt.Errorf("failed to prepare systemd writable paths: %w", err)
	}

	serviceContent := buildSystemdUnit(binaryPath)

	servicePath := fmt.Sprintf("/etc/systemd/system/%s.service", appName)

	// Write service file
	if err := os.WriteFile(servicePath, []byte(serviceContent), 0o644); err != nil {
		return fmt.Errorf("failed to write service file: %w", err)
	}

	// Copy binary if not already in place
	if exePath, err := os.Executable(); err == nil && exePath != binaryPath {
		if err := copyBinary(exePath, binaryPath); err != nil {
			return fmt.Errorf("failed to copy binary: %w", err)
		}
	}

	// Reload systemd
	if err := exec.Command("systemctl", "daemon-reload").Run(); err != nil {
		return fmt.Errorf("failed to reload systemd: %w", err)
	}

	// Enable service
	if err := exec.Command("systemctl", "enable", appName).Run(); err != nil {
		return fmt.Errorf("failed to enable service: %w", err)
	}

	fmt.Printf("%s%s\n", ok(), outputText("service_installed_at", "path", servicePath))
	fmt.Printf("%s%s\n", ok(), outputText("binary_installed_at", "path", binaryPath))
	fmt.Println()
	fmt.Println(outputText("to_start_service"))
	fmt.Printf("  sudo systemctl start %s\n", appName)
	fmt.Println()
	fmt.Println(outputText("to_check_status"))
	fmt.Printf("  sudo systemctl status %s\n", appName)

	return nil
}

// uninstallSystemd removes systemd service
func uninstallSystemd() error {
	servicePath := fmt.Sprintf("/etc/systemd/system/%s.service", appName)

	// Stop service if running
	if err := exec.Command("systemctl", "stop", appName).Run(); err != nil {
		fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
	}

	// Disable service
	if err := exec.Command("systemctl", "disable", appName).Run(); err != nil {
		fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
	}

	// Remove service file
	if err := os.Remove(servicePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove service file: %w", err)
	}

	// Reload systemd
	if err := exec.Command("systemctl", "daemon-reload").Run(); err != nil {
		fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
	}

	fmt.Printf("%sService uninstalled: %s\n", ok(), servicePath)
	return nil
}

// installOpenRC creates an OpenRC service file for Alpine, Gentoo, and Devuan.
func installOpenRC() error {
	binaryPath := GetBinaryPath()
	rcPath := fmt.Sprintf("/etc/init.d/%s", appName)

	rcContent := buildOpenRCScript(binaryPath)
	if err := os.MkdirAll(filepath.Dir(rcPath), 0o755); err != nil {
		return fmt.Errorf("failed to create OpenRC init directory: %w", err)
	}

	if err := os.WriteFile(rcPath, []byte(rcContent), 0o755); err != nil {
		return fmt.Errorf("failed to write OpenRC init script: %w", err)
	}

	// Copy binary
	if exePath, err := os.Executable(); err == nil && exePath != binaryPath {
		if err := copyBinary(exePath, binaryPath); err != nil {
			return fmt.Errorf("failed to copy binary: %w", err)
		}
	}

	// Enable on default runlevel
	if err := exec.Command("rc-update", "add", appName, "default").Run(); err != nil {
		return fmt.Errorf("failed to enable OpenRC service: %w", err)
	}

	fmt.Printf("%s%s\n", ok(), outputText("platform_service_installed", "platform", "OpenRC", "path", rcPath))
	return nil
}

// uninstallOpenRC removes an OpenRC service file.
func uninstallOpenRC() error {
	rcPath := fmt.Sprintf("/etc/init.d/%s", appName)

	if err := exec.Command("rc-service", appName, "stop").Run(); err != nil {
		fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
	}
	if err := exec.Command("rc-update", "del", appName).Run(); err != nil {
		fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
	}

	if err := os.Remove(rcPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove OpenRC init script: %w", err)
	}

	fmt.Printf("%s%s\n", ok(), outputText("platform_service_uninstalled", "platform", "OpenRC"))
	return nil
}

// installSysV creates a SysVinit init.d script (Debian/Ubuntu update-rc.d or
// RHEL/CentOS chkconfig).
func installSysV() error {
	binaryPath := GetBinaryPath()
	initPath := fmt.Sprintf("/etc/init.d/%s", appName)

	initContent := buildSysVScript(binaryPath)

	if err := os.WriteFile(initPath, []byte(initContent), 0o755); err != nil {
		return fmt.Errorf("failed to write SysV init script: %w", err)
	}

	// Copy binary
	if exePath, err := os.Executable(); err == nil && exePath != binaryPath {
		if err := copyBinary(exePath, binaryPath); err != nil {
			return fmt.Errorf("failed to copy binary: %w", err)
		}
	}

	// Enable on boot
	if _, err := exec.LookPath("update-rc.d"); err == nil {
		if err := exec.Command("update-rc.d", appName, "defaults").Run(); err != nil {
			fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
		}
	} else if _, err := exec.LookPath("chkconfig"); err == nil {
		for _, args := range [][]string{{"--add", appName}, {appName, "on"}} {
			if err := exec.Command("chkconfig", args...).Run(); err != nil {
				fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
			}
		}
	}

	fmt.Printf("%s%s\n", ok(), outputText("platform_service_installed", "platform", "SysV init", "path", initPath))
	return nil
}

// uninstallSysV removes a SysVinit init.d script.
func uninstallSysV() error {
	initPath := fmt.Sprintf("/etc/init.d/%s", appName)

	if err := exec.Command(initPath, "stop").Run(); err != nil {
		fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
	}

	if _, err := exec.LookPath("update-rc.d"); err == nil {
		if err := exec.Command("update-rc.d", "-f", appName, "remove").Run(); err != nil {
			fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
		}
	} else if _, err := exec.LookPath("chkconfig"); err == nil {
		if err := exec.Command("chkconfig", "--del", appName).Run(); err != nil {
			fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
		}
	}

	if err := os.Remove(initPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove SysV init script: %w", err)
	}

	fmt.Printf("%s%s\n", ok(), outputText("platform_service_uninstalled", "platform", "SysV init"))
	return nil
}

// runitLinkPath returns the path of the symlink that enables the runit service.
// Distributions supervise either /var/service or /service; the first existing
// runsvdir wins so install, disable, uninstall, and status all agree.
func runitLinkPath() string {
	for _, dir := range []string{"/var/service", "/service", "/etc/runit/runsvdir/current"} {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return filepath.Join(dir, appName)
		}
	}
	return filepath.Join("/var/service", appName)
}

func s6ScanDir() string {
	entries, err := os.ReadDir("/proc")
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if _, err := strconv.Atoi(entry.Name()); err != nil {
				continue
			}
			data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
			if err != nil {
				continue
			}
			args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
			if len(args) < 2 || filepath.Base(args[0]) != "s6-svscan" {
				continue
			}
			for _, arg := range args[1:] {
				if arg != "" && !strings.HasPrefix(arg, "-") {
					return arg
				}
			}
		}
	}
	return "/run/service"
}

func s6LinkPath() string {
	return filepath.Join(s6ScanDir(), appName)
}

// installRunit creates runit service
func installRunit() error {
	svDir := fmt.Sprintf("/etc/sv/%s", appName)
	binaryPath := GetBinaryPath()

	// Create service directory
	if err := os.MkdirAll(svDir, 0o755); err != nil {
		return fmt.Errorf("failed to create service directory: %w", err)
	}

	runScript := buildRunitRunScript(binaryPath)

	runPath := filepath.Join(svDir, "run")
	if err := os.WriteFile(runPath, []byte(runScript), 0o755); err != nil {
		return fmt.Errorf("failed to write run script: %w", err)
	}

	// Create log service directory
	logDir := filepath.Join(svDir, "log")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return fmt.Errorf("failed to create log directory: %w", err)
	}

	// PART 24: svlogd writes into the standard log directory, not a relative path.
	svlogdDir := fmt.Sprintf("/var/log/%s/%s", orgName, appName)
	if err := os.MkdirAll(svlogdDir, 0o755); err != nil {
		return fmt.Errorf("failed to create log destination: %w", err)
	}

	logRunScript := buildRunitLogRunScript()
	logRunPath := filepath.Join(logDir, "run")
	if err := os.WriteFile(logRunPath, []byte(logRunScript), 0o755); err != nil {
		return fmt.Errorf("failed to write log run script: %w", err)
	}

	// Copy binary if not already in place
	if exePath, err := os.Executable(); err == nil && exePath != binaryPath {
		if err := copyBinary(exePath, binaryPath); err != nil {
			return fmt.Errorf("failed to copy binary: %w", err)
		}
	}

	// Link into the active runsvdir so the service starts on boot
	linkPath := runitLinkPath()
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		return fmt.Errorf("failed to create runit service directory: %w", err)
	}
	if err := os.Symlink(svDir, linkPath); err != nil {
		return fmt.Errorf("failed to enable runit service: %w", err)
	}

	fmt.Printf("%s%s\n", ok(), outputText("platform_service_installed", "platform", "Runit", "path", svDir))
	return nil
}

// uninstallRunit removes runit service
func uninstallRunit() error {
	svDir := fmt.Sprintf("/etc/sv/%s", appName)
	linkPath := runitLinkPath()

	if _, err := os.Lstat(linkPath); os.IsNotExist(err) {
		return os.RemoveAll(svDir)
	} else if err != nil {
		return fmt.Errorf("failed to inspect runit service link: %w", err)
	}

	// Stop service
	if err := exec.Command("sv", "stop", appName).Run(); err != nil {
		return fmt.Errorf("failed to stop runit service: %w", err)
	}

	// Remove link
	if err := os.Remove(linkPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove runit service link: %w", err)
	}

	// Remove service directory
	if err := os.RemoveAll(svDir); err != nil {
		return fmt.Errorf("failed to remove runit service directory: %w", err)
	}

	fmt.Printf("%s%s\n", ok(), outputText("platform_service_uninstalled", "platform", "Runit"))
	return nil
}

func installS6() error {
	svDir := filepath.Join("/etc/s6/sv", appName)
	if err := os.MkdirAll(filepath.Join(svDir, "log"), 0o755); err != nil {
		return fmt.Errorf("create s6 service directory: %w", err)
	}
	binaryPath := GetBinaryPath()
	if err := os.WriteFile(filepath.Join(svDir, "run"), []byte(buildRunitRunScript(binaryPath)), 0o755); err != nil {
		return fmt.Errorf("write s6 run script: %w", err)
	}
	logDir := filepath.Join("/var/log", orgName, appName)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return fmt.Errorf("create s6 log destination: %w", err)
	}
	if err := os.WriteFile(filepath.Join(svDir, "log", "run"), []byte(buildS6LogRunScript()), 0o755); err != nil {
		return fmt.Errorf("write s6 log script: %w", err)
	}
	if exePath, err := os.Executable(); err == nil && exePath != binaryPath {
		if err := copyBinary(exePath, binaryPath); err != nil {
			return fmt.Errorf("copy binary: %w", err)
		}
	}
	linkPath := s6LinkPath()
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		return fmt.Errorf("create s6 scan directory: %w", err)
	}
	if err := os.Symlink(svDir, linkPath); err != nil {
		return fmt.Errorf("enable s6 service: %w", err)
	}
	if err := exec.Command("s6-svscanctl", "-a", filepath.Dir(linkPath)).Run(); err != nil {
		return fmt.Errorf("rescan s6 services: %w", err)
	}
	return nil
}

func uninstallS6() error {
	linkPath := s6LinkPath()
	if _, err := os.Lstat(linkPath); err == nil {
		if err := exec.Command("s6-svc", "-d", linkPath).Run(); err != nil {
			return fmt.Errorf("stop s6 service: %w", err)
		}
		if err := os.Remove(linkPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove s6 service link: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect s6 service link: %w", err)
	}
	if err := os.RemoveAll(filepath.Join("/etc/s6/sv", appName)); err != nil {
		return fmt.Errorf("remove s6 service directory: %w", err)
	}
	return nil
}

// findAvailableMacOSSystemID scans the macOS-safe system range from 399 down
// to 200 and returns the first ID usable as both UID and GID: not reserved,
// not in the user database, and not in the group database (PART 23 macOS
// UID/GID ranges — same reservedIDs list as Linux applies).
func findAvailableMacOSSystemID() (int, error) {
	for id := 399; id >= 200; id-- {
		if reservedIDs[id] {
			continue
		}
		// Check if UID is already in use.
		if _, err := user.LookupId(strconv.Itoa(id)); err == nil {
			continue
		}
		// Check if GID is already in use.
		if _, err := user.LookupGroupId(strconv.Itoa(id)); err == nil {
			continue
		}
		return id, nil
	}
	return 0, fmt.Errorf("no available UID/GID in macOS safe range 200-399")
}

// createMacOSServiceUser creates the hidden macOS service account and matching
// group via dscl (PART 23 macOS sequence): group first, then the user with
// matching UID/GID, no shell, starred password, and IsHidden=1 so the account
// never appears on the login window.
func createMacOSServiceUser(name string, id int, homeDir string) error {
	commands := [][]string{
		// Create group
		{"dscl", ".", "-create", "/Groups/" + name},
		{"dscl", ".", "-create", "/Groups/" + name, "PrimaryGroupID", strconv.Itoa(id)},
		{"dscl", ".", "-create", "/Groups/" + name, "Password", "*"},
		// Create user
		{"dscl", ".", "-create", "/Users/" + name},
		{"dscl", ".", "-create", "/Users/" + name, "UniqueID", strconv.Itoa(id)},
		{"dscl", ".", "-create", "/Users/" + name, "PrimaryGroupID", strconv.Itoa(id)},
		{"dscl", ".", "-create", "/Users/" + name, "UserShell", "/usr/bin/false"},
		{"dscl", ".", "-create", "/Users/" + name, "RealName", name + " service account"},
		{"dscl", ".", "-create", "/Users/" + name, "NFSHomeDirectory", homeDir},
		{"dscl", ".", "-create", "/Users/" + name, "Password", "*"},
		// Hide user from login window
		{"dscl", ".", "-create", "/Users/" + name, "IsHidden", "1"},
	}

	for _, cmd := range commands {
		if err := exec.Command(cmd[0], cmd[1:]...).Run(); err != nil {
			return fmt.Errorf("failed to run %v: %w", cmd, err)
		}
	}
	return nil
}

// installLaunchd creates macOS launchd plist
func installLaunchd() error {
	binaryPath := GetBinaryPath()
	plistPath := fmt.Sprintf("/Library/LaunchDaemons/%s.plist", launchdLabel)

	// PART 23: --install only writes, enables, and starts the service. The macOS
	// service account and runtime directories are provisioned by the binary at
	// normal startup (Server Startup Sequence step 8), never here.

	plistContent := buildLaunchdPlist(binaryPath)

	// Write plist file
	if err := os.WriteFile(plistPath, []byte(plistContent), 0o644); err != nil {
		return fmt.Errorf("failed to write plist file: %w", err)
	}

	// Copy binary
	if exePath, err := os.Executable(); err == nil && exePath != binaryPath {
		if err := copyBinary(exePath, binaryPath); err != nil {
			return fmt.Errorf("failed to copy binary: %w", err)
		}
	}

	fmt.Printf("%s%s\n", ok(), outputText("platform_service_installed", "platform", "LaunchDaemon", "path", plistPath))
	fmt.Println()
	fmt.Println("To load the service:")
	fmt.Printf("  sudo launchctl load %s\n", plistPath)

	return nil
}

// uninstallLaunchd removes macOS launchd plist
func uninstallLaunchd() error {
	plistPath := fmt.Sprintf("/Library/LaunchDaemons/%s.plist", launchdLabel)

	// Unload if running
	if err := exec.Command("launchctl", "unload", plistPath).Run(); err != nil {
		fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
	}

	// Remove plist
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove plist file: %w", err)
	}

	fmt.Printf("%s%s\n", ok(), outputText("platform_service_uninstalled", "platform", "LaunchDaemon"))
	return nil
}

// installBSDRC creates BSD rc.d script
func installBSDRC() error {
	binaryPath := GetBinaryPath()
	rcPath := fmt.Sprintf("/usr/local/etc/rc.d/%s", appName)

	rcContent := buildBSDRCScript(binaryPath)

	if err := os.WriteFile(rcPath, []byte(rcContent), 0o755); err != nil {
		return fmt.Errorf("failed to write rc.d script: %w", err)
	}

	// Copy binary
	if exePath, err := os.Executable(); err == nil && exePath != binaryPath {
		if err := copyBinary(exePath, binaryPath); err != nil {
			return fmt.Errorf("failed to copy binary: %w", err)
		}
	}

	fmt.Printf("%s%s\n", ok(), outputText("platform_service_installed", "platform", "BSD rc.d", "path", rcPath))
	fmt.Println()
	fmt.Printf("Add '%s_enable=\"YES\"' to /etc/rc.conf\n", appName)
	fmt.Println()
	fmt.Println(outputText("to_start_service"))
	fmt.Printf("  service %s start\n", appName)

	return nil
}

// uninstallBSDRC removes BSD rc.d script
func uninstallBSDRC() error {
	rcPath := fmt.Sprintf("/usr/local/etc/rc.d/%s", appName)

	// Stop service
	if err := exec.Command("service", appName, "stop").Run(); err != nil {
		fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
	}

	// Remove script
	if err := os.Remove(rcPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove rc.d script: %w", err)
	}

	fmt.Printf("%s%s\n", ok(), outputText("platform_service_uninstalled", "platform", "BSD rc.d"))
	return nil
}

// copyBinary copies the binary to the destination
func copyBinary(src, dst string) error {
	// Create destination directory if needed
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	// Read source
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}

	// Write to destination
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		return err
	}

	return nil
}

// Start starts the service
func Start() error {
	if handled, err := lifecycleGuard("start"); handled {
		return err
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		return exec.Command("systemctl", "start", appName).Run()
	case ServiceOpenRC:
		return exec.Command("rc-service", appName, "start").Run()
	case ServiceSysV:
		return exec.Command("/etc/init.d/"+appName, "start").Run()
	case ServiceRunit:
		return exec.Command("sv", "start", appName).Run()
	case ServiceS6:
		return exec.Command("s6-svc", "-u", s6LinkPath()).Run()
	case ServiceLaunchd:
		plistPath := fmt.Sprintf("/Library/LaunchDaemons/%s.plist", launchdLabel)
		return exec.Command("launchctl", "load", plistPath).Run()
	case ServiceWindows:
		return exec.Command("sc.exe", "start", appName).Run()
	case ServiceBSDRC:
		return exec.Command("service", appName, "start").Run()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// Stop stops the service
func Stop() error {
	if handled, err := lifecycleGuard("stop"); handled {
		return err
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		return exec.Command("systemctl", "stop", appName).Run()
	case ServiceOpenRC:
		return exec.Command("rc-service", appName, "stop").Run()
	case ServiceSysV:
		return exec.Command("/etc/init.d/"+appName, "stop").Run()
	case ServiceRunit:
		return exec.Command("sv", "stop", appName).Run()
	case ServiceS6:
		return exec.Command("s6-svc", "-d", s6LinkPath()).Run()
	case ServiceLaunchd:
		plistPath := fmt.Sprintf("/Library/LaunchDaemons/%s.plist", launchdLabel)
		return exec.Command("launchctl", "unload", plistPath).Run()
	case ServiceWindows:
		return exec.Command("sc.exe", "stop", appName).Run()
	case ServiceBSDRC:
		return exec.Command("service", appName, "stop").Run()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// Restart restarts the service
func Restart() error {
	if handled, err := lifecycleGuard("restart"); handled {
		return err
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		return exec.Command("systemctl", "restart", appName).Run()
	case ServiceOpenRC:
		return exec.Command("rc-service", appName, "restart").Run()
	case ServiceSysV:
		return exec.Command("/etc/init.d/"+appName, "restart").Run()
	case ServiceRunit:
		return exec.Command("sv", "restart", appName).Run()
	case ServiceS6:
		return exec.Command("s6-svc", "-r", s6LinkPath()).Run()
	case ServiceLaunchd:
		if err := Stop(); err != nil {
			return err
		}
		return Start()
	case ServiceWindows:
		if err := exec.Command("sc.exe", "stop", appName).Run(); err != nil {
			return fmt.Errorf("failed to stop service: %w", err)
		}
		return exec.Command("sc.exe", "start", appName).Run()
	case ServiceBSDRC:
		return exec.Command("service", appName, "restart").Run()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// Reload sends reload signal to the service
func Reload() error {
	if handled, err := lifecycleGuard("reload"); handled {
		return err
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		return exec.Command("systemctl", "reload", appName).Run()
	case ServiceOpenRC:
		return exec.Command("rc-service", appName, "reload").Run()
	case ServiceSysV:
		return exec.Command("/etc/init.d/"+appName, "reload").Run()
	case ServiceRunit:
		return exec.Command("sv", "hup", appName).Run()
	case ServiceS6:
		return Restart()
	default:
		// For others, restart is the fallback
		return Restart()
	}
}

// Disable stops the service and prevents it from starting on boot, but does
// not remove the service files (unlike Uninstall).
func Disable() error {
	if handled, err := lifecycleGuard("disable"); handled {
		return err
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		if err := exec.Command("systemctl", "stop", appName).Run(); err != nil {
			return fmt.Errorf("failed to stop service: %w", err)
		}
		return exec.Command("systemctl", "disable", appName).Run()
	case ServiceOpenRC:
		if err := exec.Command("rc-service", appName, "stop").Run(); err != nil {
			return fmt.Errorf("failed to stop service: %w", err)
		}
		return exec.Command("rc-update", "del", appName).Run()
	case ServiceSysV:
		if err := exec.Command("/etc/init.d/"+appName, "stop").Run(); err != nil {
			return fmt.Errorf("failed to stop service: %w", err)
		}
		if _, err := exec.LookPath("update-rc.d"); err == nil {
			return exec.Command("update-rc.d", appName, "disable").Run()
		}
		return exec.Command("chkconfig", appName, "off").Run()
	case ServiceRunit:
		enabledDir := runitLinkPath()
		if err := exec.Command("sv", "stop", appName).Run(); err != nil {
			return fmt.Errorf("failed to stop service: %w", err)
		}
		// Disable only removes the symlink from the active service directory;
		// the service definition under /etc/sv is left in place.
		if err := os.Remove(enabledDir); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to disable runit service: %w", err)
		}
		return nil
	case ServiceS6:
		if err := exec.Command("s6-svc", "-d", s6LinkPath()).Run(); err != nil {
			return fmt.Errorf("failed to stop service: %w", err)
		}
		if err := os.Remove(s6LinkPath()); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to disable s6 service: %w", err)
		}
		return exec.Command("s6-svscanctl", "-a", s6ScanDir()).Run()
	case ServiceLaunchd:
		plistPath := fmt.Sprintf("/Library/LaunchDaemons/%s.plist", launchdLabel)
		if err := exec.Command("launchctl", "unload", plistPath).Run(); err != nil {
			return fmt.Errorf("failed to stop service: %w", err)
		}
		return exec.Command("launchctl", "disable", fmt.Sprintf("system/%s", launchdLabel)).Run()
	case ServiceWindows:
		if err := exec.Command("sc.exe", "stop", appName).Run(); err != nil {
			return fmt.Errorf("failed to stop service: %w", err)
		}
		return exec.Command("sc.exe", "config", appName, "start=", "disabled").Run()
	case ServiceBSDRC:
		if err := exec.Command("service", appName, "stop").Run(); err != nil {
			fmt.Printf("%s\n", outputText("service_warning", "error", err.Error()))
		}
		return exec.Command("sysrc", fmt.Sprintf("%s_enable=NO", appName)).Run()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// Status reports the current installed/running/enabled state of the service,
// plus its PID if running (AI.md 30149-30169, PART 8/23).
type Status struct {
	Installed bool
	Running   bool
	Enabled   bool
	PID       int
}

// GetStatus probes the detected service manager (and, as a fallback, the PID
// file) to determine whether the service is installed, running, and enabled
// to auto-start.
func GetStatus() Status {
	var st Status

	switch DetectServiceManager() {
	case ServiceSystemd:
		servicePath := fmt.Sprintf("/etc/systemd/system/%s.service", appName)
		if _, err := os.Stat(servicePath); err == nil {
			st.Installed = true
		}
		if out, err := exec.Command("systemctl", "is-active", appName).Output(); err == nil {
			st.Running = strings.TrimSpace(string(out)) == "active"
		}
		if out, err := exec.Command("systemctl", "is-enabled", appName).Output(); err == nil {
			st.Enabled = strings.TrimSpace(string(out)) == "enabled"
		}
	case ServiceOpenRC:
		svcPath := "/etc/init.d/" + appName
		if _, err := os.Stat(svcPath); err == nil {
			st.Installed = true
		}
		st.Running = exec.Command("rc-service", appName, "status").Run() == nil
		if out, err := exec.Command("rc-update", "show").Output(); err == nil {
			st.Enabled = strings.Contains(string(out), appName)
		}
	case ServiceSysV:
		svcPath := "/etc/init.d/" + appName
		if _, err := os.Stat(svcPath); err == nil {
			st.Installed = true
			st.Running = exec.Command(svcPath, "status").Run() == nil
		}
		if out, err := exec.Command("chkconfig", "--list", appName).Output(); err == nil {
			st.Enabled = strings.Contains(string(out), "3:on")
		}
	case ServiceRunit:
		svcPath := "/etc/sv/" + appName
		if _, err := os.Stat(svcPath); err == nil {
			st.Installed = true
		}
		st.Running = exec.Command("sv", "status", appName).Run() == nil
		if _, err := os.Lstat(runitLinkPath()); err == nil {
			st.Enabled = true
		}
	case ServiceS6:
		svcPath := filepath.Join("/etc/s6/sv", appName)
		if _, err := os.Stat(svcPath); err == nil {
			st.Installed = true
		}
		if out, err := exec.Command("s6-svstat", s6LinkPath()).Output(); err == nil {
			st.Running = strings.HasPrefix(strings.TrimSpace(string(out)), "up ")
		}
		if _, err := os.Lstat(s6LinkPath()); err == nil {
			st.Enabled = true
		}
	case ServiceLaunchd:
		plistPath := fmt.Sprintf("/Library/LaunchDaemons/%s.plist", launchdLabel)
		if _, err := os.Stat(plistPath); err == nil {
			st.Installed = true
			st.Enabled = true
		}
		st.Running = exec.Command("launchctl", "list", launchdLabel).Run() == nil
	case ServiceWindows:
		if out, err := exec.Command("sc.exe", "query", appName).Output(); err == nil {
			st.Installed = true
			st.Running = strings.Contains(string(out), "RUNNING")
		}
		if out, err := exec.Command("sc.exe", "qc", appName).Output(); err == nil {
			st.Enabled = strings.Contains(string(out), "AUTO_START")
		}
	case ServiceBSDRC:
		svcPath := "/usr/local/etc/rc.d/" + appName
		if _, err := os.Stat(svcPath); err == nil {
			st.Installed = true
			st.Running = exec.Command("service", appName, "status").Run() == nil
		}
		if out, err := exec.Command("sysrc", "-n", appName+"_enable").Output(); err == nil {
			st.Enabled = strings.TrimSpace(string(out)) == "YES"
		}
	}

	// The PID file is authoritative for "running" and supplies the PID,
	// regardless of what the service manager reports.
	if paths.PIDFilesSupported() {
		if running, foundPID, err := pid.CheckPIDFile(paths.GetPIDFile(appName)); err == nil && running {
			st.Running = true
			st.PID = foundPID
		}
	}

	return st
}

// PrintHelp prints service subcommand help to stdout.
func PrintHelp(_ string, lang ...string) {
	if len(lang) > 0 {
		SetOutputLanguage(lang[0])
	}
	fmt.Printf(`%s

start                                 - %s
stop                                  - %s
restart                               - %s
reload                                - %s

--install                              - %s
--disable                              - %s
--uninstall                            - %s
`, outputText("service_help_title"), outputText("start_service"), outputText("stop_service"), outputText("restart_service"), outputText("reload_service"), outputText("install_service"), outputText("disable_service"), outputText("uninstall_service"))

	st := GetStatus()

	installedStr := outputText("not_installed")
	if st.Installed {
		installedStr = outputText("installed")
	}

	stateStr := outputText("stopped")
	switch {
	case st.Running:
		stateStr = outputText("running")
	case st.Installed && !st.Enabled:
		stateStr = outputText("disabled")
	}

	enabledStr := outputText("disabled")
	if st.Enabled {
		enabledStr = outputText("enabled")
	}

	fmt.Println()
	fmt.Println(outputText("current_status"))
	fmt.Printf("  %-12s %s\n", outputText("service_label"), installedStr)
	fmt.Printf("  %-12s %s\n", outputText("state_label"), stateStr)
	fmt.Printf("  %-12s %s\n", outputText("auto_start_label"), enabledStr)
	if st.Running {
		fmt.Printf("  PID:        %d\n", st.PID)
	}
}

// RestartAfterUpdate restarts the installed system service after a self-update
// replaced the binary on disk (PART 22 "Service-Aware Update"): systemctl
// restart, launchctl kickstart -k, service restart, or sc stop/start,
// depending on the detected manager. It reports true when the service
// manager performed the restart. It reports false with a nil error when no
// running system service applies (not elevated, not installed, or not
// running), so the caller falls back to re-exec'ing the new binary in place.
func RestartAfterUpdate() (bool, error) {
	if !isElevated() {
		return false, nil
	}
	st := GetStatus()
	if !st.Installed || !st.Running {
		return false, nil
	}
	markerPath, markerErr := writeUpdateRestartMarker()
	if markerErr != nil {
		fmt.Printf("service: could not mark update restart reason: %v\n", markerErr)
	}
	defer func() {
		if markerPath != "" {
			_ = os.Remove(markerPath)
		}
	}()
	switch DetectServiceManager() {
	case ServiceSystemd:
		return true, exec.Command("systemctl", "restart", appName).Run()
	case ServiceOpenRC:
		return true, exec.Command("rc-service", appName, "restart").Run()
	case ServiceSysV:
		return true, exec.Command("/etc/init.d/"+appName, "restart").Run()
	case ServiceRunit:
		return true, exec.Command("sv", "restart", appName).Run()
	case ServiceS6:
		return true, exec.Command("s6-svc", "-r", s6LinkPath()).Run()
	case ServiceLaunchd:
		return true, exec.Command("launchctl", "kickstart", "-k", "system/"+launchdLabel).Run()
	case ServiceWindows:
		if err := StopWindowsServiceForUpdate(); err != nil {
			return true, err
		}
		return true, StartWindowsServiceForUpdate()
	case ServiceBSDRC:
		return true, exec.Command("service", appName, "restart").Run()
	default:
		return false, nil
	}
}

// ConsumeUpdateRestartMarker reports whether a service-manager stop belongs to
// an update restart and removes the marker when the service account can do so.
func ConsumeUpdateRestartMarker() bool {
	path := filepath.Join(paths.GetDataDir(appName), updateRestartMarkerName)
	data, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(data)) != "update restart" {
		return false
	}
	_ = os.Remove(path)
	return true
}

func writeUpdateRestartMarker() (string, error) {
	dir := paths.GetDataDir(appName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, updateRestartMarkerName)
	if err := os.WriteFile(path, []byte("update restart\n"), 0o644); err != nil {
		return "", err
	}
	return path, nil
}
