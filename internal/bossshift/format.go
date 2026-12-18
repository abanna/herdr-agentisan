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
	if len(missing) != 0 {
		state = strings.Join(missing, " | ") + "\n" + state
	}

	// The total includes its own line. State includes any leading warning.
	counts := fmt.Sprintf("Bytes: state=%d rules=%d progress=%d total=", len(state), len(rules), len(progress))
	total := len(state) + len(rules) + len(progress) + len(counts) + len("00000\n")
	if total > readInLimit {
		return "", fmt.Errorf("%w: %s%d exceeds %d bytes", ErrRecord, counts, total, readInLimit)
	}
	return state + rules + progress + counts + fmt.Sprintf("%05d\n", total), nil
}
