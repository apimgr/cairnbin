package paths

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// EnforcePrivatePath fixes a private file or directory tree to owner-only
// access. App-owned path symlinks are repaired at their targets; nested links
// inside a tree are never followed.
func EnforcePrivatePath(path string, createDirectory bool) error {
	target, err := ResolveAppPath(path)
	if err != nil {
		return privatePathError(path, 0, err)
	}
	if original, absErr := filepath.Abs(path); absErr == nil && target != original {
		log.Printf("[paths] resolved app path %s -> %s", path, target)
	}
	info, err := os.Stat(target)
	if os.IsNotExist(err) {
		if !createDirectory {
			return nil
		}
		if err := os.MkdirAll(target, 0o700); err != nil {
			return privatePathError(path, 0, err)
		}
		info, err = os.Stat(target)
	}
	if err != nil {
		return privatePathError(path, 0, err)
	}
	if !info.IsDir() {
		if err := os.Chmod(target, 0o600); err != nil {
			if secureErr := toleratePrivateMode(path, info.Mode().Perm(), err); secureErr != nil {
				return secureErr
			}
		}
		if err := enforcePrivateACL(target, false); err != nil {
			return privatePathError(path, info.Mode().Perm(), err)
		}
		return nil
	}
	if err := os.Chmod(target, 0o700); err != nil {
		if secureErr := toleratePrivateMode(path, info.Mode().Perm(), err); secureErr != nil {
			return secureErr
		}
	}
	return filepath.WalkDir(target, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return privatePathWalkError(current, walkErr)
		}
		item, err := os.Lstat(current)
		if err != nil {
			return privatePathWalkError(current, err)
		}
		if item.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		mode := os.FileMode(0o600)
		if entry.IsDir() {
			mode = 0o700
		}
		if err := os.Chmod(current, mode); err != nil {
			if secureErr := toleratePrivateMode(current, item.Mode().Perm(), err); secureErr != nil {
				return secureErr
			}
		}
		if err := enforcePrivateACL(current, entry.IsDir()); err != nil {
			return privatePathError(current, item.Mode().Perm(), err)
		}
		return nil
	})
}

func privatePathWalkError(path string, cause error) error {
	if os.IsNotExist(cause) {
		return nil
	}
	return privatePathError(path, 0, cause)
}

func toleratePrivateMode(path string, mode os.FileMode, cause error) error {
	if mode.Perm()&0o077 != 0 {
		return privatePathError(path, mode.Perm(), cause)
	}
	log.Printf("[paths] warning: private path %s mode %04o could not be changed: %v", path, mode.Perm(), cause)
	return nil
}

// ResolveAppPath follows an app-owned path symlink chain to its target. A
// dangling link resolves to its final target path so callers can create it.
func ResolveAppPath(path string) (string, error) {
	return resolveAppPath(path, 0)
}

func resolveAppPath(path string, depth int) (string, error) {
	if depth >= 255 {
		return "", fmt.Errorf("too many symbolic links")
	}
	current, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	volume := filepath.VolumeName(current)
	remaining := strings.TrimLeft(strings.TrimPrefix(current, volume), string(filepath.Separator))
	root := volume + string(filepath.Separator)
	if volume == "" {
		root = string(filepath.Separator)
	}
	if remaining == "" {
		return root, nil
	}
	parts := strings.Split(remaining, string(filepath.Separator))
	prefix := root
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		candidate := filepath.Join(prefix, part)
		info, err := os.Lstat(candidate)
		if os.IsNotExist(err) {
			return filepath.Join(append([]string{candidate}, parts[i+1:]...)...), nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(candidate)
			if err != nil {
				return "", err
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(prefix, target)
			}
			if tail := filepath.Join(parts[i+1:]...); tail != "." {
				target = filepath.Join(target, tail)
			}
			return resolveAppPath(target, depth+1)
		}
		prefix = candidate
	}
	return prefix, nil
}

// EnforceUserPrivatePath secures one user-owned credential file. Windows
// custom paths receive a protected ACL for the current user; normal profile
// paths retain the platform's existing private-file behavior.
func EnforceUserPrivatePath(path string) error {
	target, err := ResolveAppPath(path)
	if err != nil {
		return privatePathError(path, 0, err)
	}
	info, err := os.Stat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return privatePathError(path, 0, err)
	}
	if !info.Mode().IsRegular() {
		return privatePathError(path, info.Mode().Perm(), fmt.Errorf("expected a regular file"))
	}
	if err := os.Chmod(target, 0o600); err != nil {
		return privatePathError(path, info.Mode().Perm(), err)
	}
	if err := enforceUserPrivateACL(target); err != nil {
		return privatePathError(path, info.Mode().Perm(), err)
	}
	return nil
}

func privatePathError(path string, mode os.FileMode, cause error) error {
	return fmt.Errorf("private path %s mode %04o: %w", path, mode.Perm(), cause)
}
