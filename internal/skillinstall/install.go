// Package skillinstall installs the herdr-workforce skill the plugin embeds
// (skills/) into a project's .claude/skills, create-only (#219). It reads no
// file of the Agentisan bundle: a skill folder already there, whoever wrote
// it, is its owner's to remove.
package skillinstall

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/abanna/herdr-agentisan/skills"
)

// Name is the skill's folder under .claude/skills.
const Name = "herdr-workforce"

var (
	// ErrProject means the project is unnamed, missing or not a directory.
	ErrProject = errors.New("not a project directory")
	// ErrPath means .claude or .claude/skills is a symlink or not a directory.
	ErrPath = errors.New("not a plain directory")
	// ErrOccupied means the skill's folder exists already.
	ErrOccupied = errors.New("the skill's folder already exists")
)

// rename publishes; a test makes it fail.
var rename = os.Rename

// Install writes the skill into projectDir's .claude/skills and returns its
// folder's absolute path. It stages the files in a temp folder beside the
// destination and publishes them with one rename, which refuses an existing
// folder: of two installs at once, the second's rename finds the first's
// folder and is refused as occupied. On an error the temp folder is removed.
func Install(projectDir string) (string, error) {
	if projectDir == "" {
		return "", fmt.Errorf("%w: none named", ErrProject)
	}
	project, err := filepath.Abs(projectDir)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrProject, err)
	}
	if info, err := os.Stat(project); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrProject, project)
	}
	skillsDir := filepath.Join(project, ".claude", "skills")
	for _, dir := range []string{filepath.Dir(skillsDir), skillsDir} {
		if err := plainDir(dir); err != nil {
			return "", err
		}
	}
	dest := filepath.Join(skillsDir, Name)
	occupied := fmt.Errorf("%w: %s exists; the owner must remove it before installing", ErrOccupied, dest)
	if _, err := os.Lstat(dest); err == nil {
		return "", occupied
	}
	stage, err := os.MkdirTemp(skillsDir, "."+Name+"-")
	if err != nil {
		return "", fmt.Errorf("stage the skill: %w", err)
	}
	defer os.RemoveAll(stage) //nolint:errcheck // best effort; empty once published
	if err := fs.WalkDir(skills.FS, Name, func(p string, d fs.DirEntry, err error) error {
		target := filepath.Join(stage, filepath.FromSlash(strings.TrimPrefix(p, Name)))
		switch {
		case err != nil:
			return err
		case d.IsDir():
			return os.MkdirAll(target, 0o755) // #nosec G301 -- instruction text the user's agents read, as the bundle's 0755
		}
		raw, err := skills.FS.ReadFile(p)
		if err == nil {
			err = os.WriteFile(target, raw, 0o644) // #nosec G306 -- instruction text, as the bundle's 0644
		}
		return err //nolint:wrapcheck // WalkDir's caller wraps it
	}); err != nil {
		return "", fmt.Errorf("stage the skill: %w", err)
	}
	if err := os.Chmod(stage, 0o755); err != nil { // #nosec G302 -- MkdirTemp makes it 0700; a skill folder is 0755
		return "", fmt.Errorf("stage the skill: %w", err)
	}
	if err := rename(stage, dest); err != nil {
		if errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.ENOTEMPTY) {
			return "", occupied
		}
		return "", fmt.Errorf("publish %s: %w", dest, err)
	}
	return dest, nil
}

// plainDir makes dir unless it exists, and refuses one that is a symlink or
// not a directory.
func plainDir(dir string) error {
	if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) { // #nosec G301 -- as above
		return fmt.Errorf("create %s: %w", dir, err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("read %s: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s is a %s", ErrPath, dir, info.Mode().Type())
	}
	return nil
}
