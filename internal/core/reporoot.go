package core

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// gitTopLevel runs `git rev-parse --show-toplevel` in dir. ran is false only when no usable git
// could be started: none on PATH, it could not be executed, or gitUsable rejects it. A git that ran
// and failed or timed out has ran true and top "".
func gitTopLevel(dir string) (top string, ran bool) {
	exe, err := exec.LookPath("git")
	if err != nil || !gitUsable(exe) {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, exe, "rev-parse", "--show-toplevel")
	command.Dir = dir
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		return "", errors.As(err, &exit) || ctx.Err() != nil
	}
	return strings.TrimSpace(string(out)), true
}

// nativeTopLevel finds the working tree of dir without git: the nearest directory, from dir
// upwards, whose .git is a git directory or a file whose "gitdir: " line names one. A .git
// directory that is not a git directory is passed over; a .git file that names none ends the
// search, as git refuses it. "" means no working tree.
func nativeTopLevel(dir string) string {
	current := filepath.FromSlash(canonicalPath(dir))
	for {
		dotGit := filepath.Join(current, ".git")
		if info, err := os.Stat(dotGit); err == nil {
			if info.IsDir() {
				if isGitDir(dotGit) {
					return current
				}
			} else {
				if gitDir, ok := readGitFile(dotGit); ok && isGitDir(gitDir) {
					return current
				}
				return ""
			}
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

// readGitFile returns the git directory a .git file names, relative paths taken from the file's
// directory.
func readGitFile(path string) (string, bool) {
	data, ok := readGitMetadata(path)
	if !ok {
		return "", false
	}
	text, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok || text == "" || strings.ContainsAny(text, "\r\n") {
		return "", false
	}
	gitDir := filepath.FromSlash(text)
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(filepath.Dir(path), gitDir)
	}
	return gitDir, true
}

// isGitDir reports whether dir is a git directory as git judges one: HEAD is a symbolic ref under
// refs/ or an object id, and objects and refs are directories, in the common directory a linked
// worktree's commondir file names.
func isGitDir(dir string) bool {
	head, ok := readGitMetadata(filepath.Join(dir, "HEAD"))
	if !ok {
		return false
	}
	text := strings.TrimSpace(string(head))
	if ref, ok := strings.CutPrefix(text, "ref:"); ok {
		if !strings.HasPrefix(strings.TrimSpace(ref), "refs/") {
			return false
		}
	} else if _, err := hex.DecodeString(text); err != nil || (len(text) != 40 && len(text) != 64) {
		return false
	}
	common := dir
	if commondir := filepath.Join(dir, "commondir"); exists(commondir) {
		data, ok := readGitMetadata(commondir)
		if !ok {
			return false // git fails on a commondir it cannot read
		}
		common = filepath.FromSlash(strings.TrimSpace(string(data)))
		if !filepath.IsAbs(common) {
			common = filepath.Join(dir, common)
		}
	}
	for _, name := range []string{"objects", "refs"} {
		if info, err := os.Stat(filepath.Join(common, name)); err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

// exists reports whether path, or a link at path, is there.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// maxGitMetadata bounds a .git file, HEAD or commondir; git writes a line, a long path at most.
const maxGitMetadata = 64 << 10

// readGitMetadata reads a regular file of at most maxGitMetadata bytes, also through links. It
// opens without blocking where the system can (O_NONBLOCK, ignored on Windows) and checks the
// opened file, so a FIFO or device put there, or swapped in after the first check, is refused
// rather than waited on or read without end.
func readGitMetadata(path string) ([]byte, bool) {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > maxGitMetadata {
		return nil, false
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, maxGitMetadata+1))
	if err != nil || len(data) > maxGitMetadata {
		return nil, false
	}
	return data, true
}
