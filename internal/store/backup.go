package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// Backup takes one consistent SQLite snapshot, including committed WAL pages.
// Publish a private file only after checking the copy. Never replace a name.
func Backup(ctx context.Context, path string) (string, error) {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".backup-*.db")
	if err != nil {
		return "", fmt.Errorf("reserve backup: %w", err)
	}
	defer os.Remove(f.Name()) //nolint:errcheck // only the hidden staging name
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close backup: %w", err)
	}
	if _, err := inspect(ctx, path, f.Name()); err != nil {
		return "", err
	}
	if _, err := Layout(ctx, f.Name()); err != nil {
		return "", err
	}
	name := filepath.Join(dir, filepath.Base(f.Name())[1:])
	if err := os.Link(f.Name(), name); err != nil {
		return "", fmt.Errorf("publish backup: %w", err)
	}
	return name, nil
}

// Layout checks the file without migrating it, and reads its schema version.
func Layout(ctx context.Context, path string) (int, error) {
	return inspect(ctx, path, "")
}

func inspect(ctx context.Context, path, dest string) (int, error) {
	u := url.URL{Scheme: "file", OmitHost: true, Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrOpen, err)
	}
	defer db.Close() //nolint:errcheck // read-only handle
	if dest != "" {
		if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
			return 0, fmt.Errorf("%w: snapshot: %w", ErrStore, err)
		}
		return 0, nil
	}
	var check string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check); err != nil {
		return 0, fmt.Errorf("%w: integrity check: %w", ErrStore, err)
	}
	if check != "ok" {
		return 0, fmt.Errorf("%w: %s", ErrStore, check)
	}
	return userVersion(ctx, db)
}
