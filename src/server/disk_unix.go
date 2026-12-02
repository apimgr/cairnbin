//go:build !windows && !netbsd && !openbsd

package server

import "syscall"

// checkDisk probes the data directory and requires at least 64 MiB free.
// Uses int64 arithmetic throughout to avoid type-mismatch across platforms:
//   - Linux:   Bavail uint64, Bsize int64
//   - FreeBSD: Bavail int64,  Bsize int64
//   - Darwin:  Bavail uint32, Bsize int32
func (s *Server) checkDisk() bool {
	dir := diskProbeDir(s.dataDir)
	if !diskProbeWrite(dir) {
		return false
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return false
	}
	free := int64(stat.Bavail) * int64(stat.Bsize)
	return free >= 64<<20
}
