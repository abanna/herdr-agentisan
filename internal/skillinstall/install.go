// Package skillinstall installs the herdr-workforce skill the plugin embeds
// (skills/) into a project's .claude/skills, create-only (#219). Only Compare reads an existing skill.
package skillinstall

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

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

// rename publishes and never replaces; a test wraps it.
var rename = renameNoReplace

// Install writes the skill into projectDir's .claude/skills and returns its
// folder's absolute path. It stages the files in a temp folder beside the
// destination and publishes them with one rename that refuses anything at the
// destination, made before or after the check, as occupied: of two installs
// at once, the second is refused. A filesystem or system without such a
// rename publishes nothing. A name the kernel takes to another folder than
// its cleaned form (a symlink, then ..) is refused. On an error the temp
// folder is removed. Limit: .claude or its skills folder swapped for a
// symlink after its check, by the same user, is followed.
func Install(projectDir string) (string, error) {
	if projectDir == "" {
		return "", fmt.Errorf("%w: none named", ErrProject)
	}
	project, err := filepath.Abs(projectDir)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrProject, err)
	}
	info, err := os.Stat(project)
	named, nerr := os.Stat(projectDir)
	if err != nil || nerr != nil || !info.IsDir() || !os.SameFile(named, info) {
		return "", fmt.Errorf("%w: %s, named %s, is no folder or not the one the name reaches", ErrProject, project, projectDir)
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
		if errors.Is(err, fs.ErrExist) {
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

// Compare checks only the shipped paths, directories before children.
// A missing file in an existing skill never licenses an install.
func Compare(repo string) string {
	root, err := os.OpenRoot(repo)
	if err != nil {
		return "unreadable project: " + err.Error()
	}
	defer root.Close() //nolint:errcheck // closing a read-only directory cannot change the comparison
	const dir = ".claude/skills/" + Name
	for _, path := range []string{".claude", ".claude/skills", dir, dir + "/SKILL.md", dir + "/references", dir + "/references/boss-loop.md", dir + "/references/messaging.md"} {
		info, err := root.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist) && !strings.HasPrefix(path, dir+"/"):
			return "absent"
		case errors.Is(err, fs.ErrNotExist):
			return "different"
		case err != nil:
			return "unreadable path: " + err.Error()
		case !strings.HasSuffix(path, ".md") && info.IsDir():
			continue
		case !info.Mode().IsRegular() || !strings.HasSuffix(path, ".md"):
			return "unreadable: expected a plain file or directory (no links) at " + path
		}
		f, err := root.Open(path)
		if err != nil {
			return "unreadable file: " + err.Error()
		}
		want, readErr := skills.FS.ReadFile(strings.TrimPrefix(path, ".claude/skills/"))
		got, err := io.ReadAll(io.LimitReader(f, int64(len(want))+1))
		if f.Close() != nil || err != nil || readErr != nil {
			return "unreadable file during comparison: " + path
		}
		if !bytes.Equal(want, got) {
			return "different"
		}
	}
	return "equal"
}
