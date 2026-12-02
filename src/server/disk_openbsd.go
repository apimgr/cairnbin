//go:build openbsd

package server

import "golang.org/x/sys/unix"

// checkDisk probes the data directory and requires at least 64 MiB free.
// OpenBSD is split out from disk_unix.go because it has no statvfs at all —
// only statfs, whose struct fields are all `F_`-prefixed (F_bsize, F_bavail,
// ...), so the shared Statfs-based implementation cannot compile against it.
func (s *Server) checkDisk() bool {
	dir := diskProbeDir(s.dataDir)
	if !diskProbeWrite(dir) {
		return false
	}
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		return false
	}
	// F_bavail is int64 and F_bsize is uint32 (32-bit arches) or uint32 on
	// amd64 as well, so the int64 arithmetic below is safe on every arch.
	free := int64(stat.F_bavail) * int64(stat.F_bsize)
	return free >= 64<<20
}
