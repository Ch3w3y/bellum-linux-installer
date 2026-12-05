package workflow

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Every recursive delete of a Bellum prefix goes through removeBellumPrefix.
// It deletes nothing until it has shown that the directory is a Bellum
// prefix this user owns: the path is safe, the directory is real and owned
// by us, Bellum's ownership manifest names exactly this path, the contents
// match what the caller expects, and nothing inside is another filesystem.

// prefixProof is what a caller must see before removing a prefix.
type prefixProof int

const (
	// proofInstalled: an uninstall. The manifest plus either a Wine prefix
	// (system.reg, drive_c) or the install-incomplete marker.
	proofInstalled prefixProof = iota
	// proofIncomplete: replacing an unfinished install. The manifest plus
	// the install-incomplete marker.
	proofIncomplete
	// proofCreatedThisRun: rolling back a prefix this run created. The
	// manifest; without one only an empty directory is removed.
	proofCreatedThisRun
)

// Directories whose contents are never a Bellum prefix.
var forbiddenRoots = []string{"/proc", "/sys", "/dev", "/run", "/boot", "/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64"}

// checkPrefixPath rejects paths that can't be a Bellum prefix, before
// anything is read from disk beyond resolving symlinks. It returns the
// physical path, with every symlink in the folders above it resolved, so
// later checks and the removal itself never pass through a link.
//
// Links above the prefix are allowed: on Fedora Atomic systems (Bazzite,
// Silverblue, Kinoite) /home is a symlink to /var/home, so the default
// ~/Games/Bellum always crosses one. The prefix itself must not be a link,
// and both the given and the resolved path must pass every check.
func checkPrefixPath(prefix string) (string, error) {
	if prefix == "" || !filepath.IsAbs(prefix) {
		return "", fmt.Errorf("refusing to remove %q: the Bellum folder must be an absolute path", prefix)
	}
	clean := filepath.Clean(prefix)
	if err := checkPrefixLocation(clean, clean); err != nil {
		return "", err
	}
	if info, err := os.Lstat(clean); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		target, _ := filepath.EvalSymlinks(clean)
		return "", fmt.Errorf("refusing to remove %q: it is a symlink (to %s), not the Bellum folder itself", clean, target)
	} else if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("cannot inspect %q: %w", clean, err)
	}
	resolved, err := resolveExisting(clean)
	if err != nil {
		return "", fmt.Errorf("cannot resolve %q: %w", clean, err)
	}
	if resolved != clean {
		if err := checkPrefixLocation(clean, resolved); err != nil {
			return "", err
		}
	}
	return resolved, nil
}

// checkPrefixLocation applies the path rules to path, naming the folder the
// user gave (shown) in any refusal.
func checkPrefixLocation(shown, path string) error {
	if path == "/" {
		return fmt.Errorf("refusing to remove %q: that is the root of the filesystem", shown)
	}
	if filepath.Base(path) != "Bellum" {
		return fmt.Errorf("refusing to remove %q: a Bellum install folder is always named Bellum", shown)
	}
	for _, root := range forbiddenRoots {
		if within(path, root) {
			return fmt.Errorf("refusing to remove %q: it is inside the system folder %s", shown, root)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		home = filepath.Clean(home)
		if within(home, path) {
			return fmt.Errorf("refusing to remove %q: it contains your home folder", shown)
		}
		if real, err := filepath.EvalSymlinks(home); err == nil && within(real, path) {
			return fmt.Errorf("refusing to remove %q: it contains your home folder", shown)
		}
	}
	return nil
}

// resolveExisting resolves the symlinks in the longest existing leading part
// of the absolute, clean path p and appends the rest unchanged, so a folder
// that doesn't exist yet still gets its physical spelling.
func resolveExisting(p string) (string, error) {
	rest := ""
	dir := p
	for {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			return filepath.Join(resolved, rest), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return p, nil
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

// samePath reports whether a and b name the same folder, however each is
// spelled (for example /home/u/Games/Bellum and /var/home/u/Games/Bellum
// when /home is a symlink to /var/home).
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	if !filepath.IsAbs(a) || !filepath.IsAbs(b) {
		return false
	}
	ra, errA := resolveExisting(a)
	rb, errB := resolveExisting(b)
	return errA == nil && errB == nil && ra == rb
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// verifyBellumPrefix proves that prefix is a Bellum prefix owned by this user
// and holding what proof requires. It changes nothing.
func verifyBellumPrefix(prefix string, proof prefixProof, files FileStore) (string, error) {
	clean, err := checkPrefixPath(prefix)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("refusing to remove %q: it is not a real directory", clean)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return "", fmt.Errorf("refusing to remove %q: it belongs to another user", clean)
	}
	manifest := filepath.Join(clean, manifestName)
	if mi, err := os.Lstat(manifest); err != nil || !mi.Mode().IsRegular() {
		return "", fmt.Errorf("refusing to remove %q: no Bellum ownership manifest (%s), so it was not created by the Bellum installer", clean, manifestName)
	}
	if _, err := readManifest(clean, files); err != nil {
		return "", fmt.Errorf("refusing to remove %q: %w", clean, err)
	}
	incomplete := isRegular(filepath.Join(clean, incompleteMarkerName))
	winePrefix := isRegular(filepath.Join(clean, "system.reg")) && isRealDir(filepath.Join(clean, "drive_c"))
	switch proof {
	case proofInstalled:
		if !incomplete && !winePrefix {
			return "", fmt.Errorf("refusing to remove %q: it has a Bellum manifest but no Wine prefix (system.reg, drive_c)", clean)
		}
	case proofIncomplete:
		if !incomplete {
			return "", fmt.Errorf("refusing to remove %q: it is not an unfinished Bellum install", clean)
		}
	}
	return clean, nil
}

// removeBellumPrefix deletes a verified Bellum prefix. It refuses, before
// deleting anything, when a directory inside is on another filesystem
// (a mounted drive or bind mount), because removing it would delete data
// that lives outside the prefix. Symlinks inside are removed, never followed.
func removeBellumPrefix(prefix string, proof prefixProof, files FileStore) error {
	if proof == proofCreatedThisRun {
		clean, err := checkPrefixPath(prefix)
		if err != nil {
			return err
		}
		if _, err := os.Lstat(clean); os.IsNotExist(err) {
			return nil
		}
		// Failed before the manifest was written: only an empty directory
		// can be ours, so remove it without recursion.
		if !isRegular(filepath.Join(clean, manifestName)) {
			if err := files.Remove(clean); err != nil {
				return fmt.Errorf("remove new prefix %q (left in place, not empty and has no Bellum manifest): %w", clean, err)
			}
			return nil
		}
	}
	clean, err := verifyBellumPrefix(prefix, proof, files)
	if err != nil {
		return err
	}
	if err := checkSingleFilesystem(clean); err != nil {
		return err
	}
	return files.RemoveAll(clean)
}

// checkSingleFilesystem walks root without following symlinks and fails if
// any directory is on a different device than root.
func checkSingleFilesystem(root string) error {
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return err
	}
	rootStat, ok := rootInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Dev != rootStat.Dev {
			return fmt.Errorf("refusing to remove %q: %s is a mount point for another filesystem; unmount it first", root, path)
		}
		return nil
	})
}

func isRegular(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func isRealDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}
