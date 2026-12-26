package bossshift

import (
	"fmt"
	"strings"
)

const readInLimit = 25000

// ReadIn identifies the team and attempt and their optional local inputs.
type ReadIn struct {
	Project, Attempt string
	Rules, Progress  string
	Short            string // Count-only snapshot.
	ShortLimit       int    // Maximum short form for this team, even when empty.
}

// Format combines the snapshot text and complete sections. A refusal
// returns no prefix, even when only the last byte would exceed the cap.
func (r ReadIn) Format(team, state string) (string, error) {
	if team == "" || team != r.Project {
		return "", fmt.Errorf("%w: snapshot team differs from project", ErrRecord)
	}
	if !attemptID.MatchString(r.Attempt) {
		return "", fmt.Errorf("%w: invalid attempt ID", ErrRecord)
	}
	header := "project: " + r.Project + "\n"
	var missing []string
	rules, err := readPart(r.Rules, "Rules", header, false, &missing)
	if err != nil {
		return "", fmt.Errorf("read Rules: %w", err)
	}
	progress, err := readPart(r.Progress, "Progress", header+"attempt: "+r.Attempt+"\n", true, &missing)
	if err != nil {
		return "", fmt.Errorf("read Progress: %w", err)
	}
	var warning string
	if len(missing) != 0 {
		warning = strings.Join(missing, " | ") + "\n"
	}

	// Count the warning and the size line itself in each form.
	size := func(n int) (string, int) {
		n += len(warning)
		counts := fmt.Sprintf("Bytes: state=%d rules=%d progress=%d total=", n, len(rules), len(progress))
		return counts, n + len(rules) + len(progress) + len(counts) + len("00000\n")
	}
	counts, total := size(len(state))
	if total > readInLimit && r.Short != "" {
		state = r.Short
		counts, total = size(len(state))
	}
	_, ceiling := size(r.ShortLimit)
	if excess := max(total, ceiling) - readInLimit; excess > 0 {
		return "", fmt.Errorf("%w: exceeds %d bytes allowing for the summary (bytes to remove from rules and progress: %d)", ErrRecord, readInLimit, excess)
	}
	return warning + state + rules + progress + counts + fmt.Sprintf("%05d\n", total), nil
}
