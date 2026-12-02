//go:build netbsd

package server

import "golang.org/x/sys/unix"

// checkDisk probes the data directory and requires at least 64 MiB free.
// NetBSD is split out from disk_unix.go because syscall.Statfs_t there is
// declared as `[0]byte` (an opaque placeholder with no fields at all), so the
// shared Statfs-based implementation cannot compile against it. NetBSD's real
// filesystem API is statvfs, exposed by x/sys/unix as Statvfs.
func (s *Server) checkDisk() bool {
	dir := diskProbeDir(s.dataDir)
	if !diskProbeWrite(dir) {
		return false
	}
	var stat unix.Statvfs_t
	if err := unix.Statvfs(dir, &stat); err != nil {
		return false
	}
	// Frsize is the fragment size — the unit f_blocks/f_bfree are counted in.
	// Bavail is the space available to unprivileged users.
	free := int64(stat.Bavail) * int64(stat.Frsize)
	return free >= 64<<20
}
