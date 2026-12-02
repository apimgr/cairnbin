//go:build windows

package server

import (
	"golang.org/x/sys/windows"
)

// checkDisk verifies that the data directory accepts a probe file.
func (s *Server) checkDisk() bool {
	dir := diskProbeDir(s.dataDir)
	if !diskProbeWrite(dir) {
		return false
	}
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return false
	}
	var freeToCaller, totalBytes, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(path, &freeToCaller, &totalBytes, &totalFree); err != nil {
		return false
	}
	return freeToCaller >= 64<<20
}
