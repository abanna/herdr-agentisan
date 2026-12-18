package bossshift

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

const endReadIn = "\n<!-- end read-in -->\n"

// readPart collects missing files for the first line. Invalid inputs refuse the block.
func readPart(path, label, header string, handoff bool, missing *[]string) (string, error) {
	if path == "" {
		return label + ": missing (not configured)\n", nil
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: want an absolute path", ErrRecord)
	}
	// #nosec G304 -- project-only setting in the user's own shared file.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_NOCTTY, 0)
	if errors.Is(err, os.ErrNotExist) {
		*missing = append(*missing, label+": missing (file not found)")
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || !ok || stat.Nlink != 1 {
		return "", fmt.Errorf("%w: want a regular file without links", ErrRecord)
	}
	raw, err := io.ReadAll(io.LimitReader(f, readInLimit+1))
	if err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	return section(string(raw), label, header, handoff)
}

// section validates only the leading handoff, allowing a final marker without LF.
func section(text, label, header string, handoff bool) (string, error) {
	text = strings.TrimSuffix(text, "\n") + "\n"
	content := text
	if handoff {
		before, _, found := strings.Cut(text, endReadIn)
		if !found {
			return "", fmt.Errorf("%w: missing end marker within %d bytes", ErrRecord, readInLimit)
		}
		content = before
		text = before + endReadIn
		label += " (handoff claim)"
	}
	if len(text) > readInLimit {
		return "", fmt.Errorf("%w: exceeds %d bytes", ErrRecord, readInLimit)
	}
	body, ok := strings.CutPrefix(content, header)
	nested := strings.Contains(content, "\nproject: ") || strings.Contains("\n"+body, "\nattempt: ")
	if !ok || strings.TrimSpace(body) == "" || nested || strings.Contains(content, endReadIn) {
		return "", fmt.Errorf("%w: wrong header, empty body or reserved line", ErrRecord)
	}
	unsafe := func(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) }
	if !utf8.ValidString(text) || strings.ContainsFunc(text, unsafe) {
		return "", fmt.Errorf("%w: invalid UTF-8 or control character", ErrRecord)
	}
	return label + ":\n" + text, nil
}
