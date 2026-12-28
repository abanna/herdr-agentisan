package dashboard

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
	"github.com/abanna/herdr-agentisan/internal/store"
)

// DigestWidth is the most characters a line of the digest holds; a longer
// one is cut, ending in "…".
const DigestWidth = 120

// The digest's columns: a PR's, then a seat's. A section's title takes a
// row's first column, so the titles head the columns.
const (
	cacheCaveat = "PRs cached, possibly incomplete. Snapshot time does not date checks.\n"
	omitted     = " (PR and seat details omitted to fit the byte limit)"

	prRow   = "%-8s %-8s %-9s %s"
	seatRow = "%-18s%-7s%4s  %-8s %6s  %-8s %s"
)

// Digest is the boss's wake as one block of text (#267), from s alone, so
// it calls neither herdr nor GitHub: the team and the snapshot's time, the
// PRs, the boss and every group's seats in the snapshot's order (A18), and
// the test slots. What s does not report is said, never shown as none.
func Digest(s snapshot.Snapshot, now time.Time) string {
	return digest(s, now, false)
}

func digest(s snapshot.Snapshot, now time.Time, short bool) string {
	var b strings.Builder
	line := func(format string, args ...any) {
		b.WriteString(cutRunes(clean(fmt.Sprintf(format, args...)), DigestWidth))
		b.WriteByte('\n')
	}
	line("%s · snapshot %s", s.Team, s.At.UTC().Format(time.RFC3339))
	p := s.Project
	if p == nil {
		p = &snapshot.Project{}
	}
	switch {
	case p.PRs == nil:
		line("PRS    not reported")
	case short:
		line("PRS    %d", len(p.PRs))
	case len(p.PRs) == 0:
		line("PRS    none open")
	default:
		line(prRow, "PRS", "ci", "codex", "merge     checks (passed/failed/waiting)")
		for _, pr := range p.PRs {
			checks := "unknown"
			if c := pr.Counts; c != nil {
				checks = fmt.Sprintf("%d/%d/%d", c.Passed, c.Failed, c.Waiting)
			}
			if pr.Head != "" {
				checks += fmt.Sprintf(" @%.7s", pr.Head)
			}
			if pr.Draft {
				checks += " draft"
			}
			line(prRow, fmt.Sprintf("  #%d", pr.Number), pr.CI, pr.Codex, fmt.Sprintf("%-9s %s", pr.Merge, checks))
		}
	}
	var seats []string
	if s.Boss != nil {
		seats = append(seats, digestSeat(s.Boss.Name+" (boss)", s.Boss.Agent, now))
	}
	for _, g := range s.Groups {
		for _, a := range g.Agents {
			seats = append(seats, digestSeat(a.Name, a, now))
		}
	}
	switch {
	case short:
		line("SEATS  %d"+omitted, len(seats))
	case len(seats) == 0:
		line("SEATS  none")
	default:
		line(seatRow, "SEATS", "agent", "ctx", "status", "idle", "item", "stage")
		for _, l := range seats {
			line("%s", l)
		}
	}
	switch {
	case p.Slots == nil:
		line("SLOTS  not reported")
	case p.Slots.Held > 0:
		line("SLOTS  %d/%d used, %d held", p.Slots.Used, p.Slots.Total, p.Slots.Held)
	default:
		line("SLOTS  %d/%d used", p.Slots.Used, p.Slots.Total)
	}
	return b.String()
}

// ShortReadInDigest returns counts and their byte ceiling for this team.
// MaxBytes bounds seat counts. UTC conversion can add a fifth year digit.
func ShortReadInDigest(s snapshot.Snapshot) (string, int) {
	const largest int64 = 1<<63 - 1
	header := cutRunes(clean(s.Team)+" · snapshot 10000-01-01T00:00:00Z", DigestWidth)
	longest := fmt.Sprintf("%s\nPRS    not reported\nSEATS  %d%s\nSLOTS  %d/%d used, %d held\n%s",
		header, snapshot.MaxBytes, omitted, largest, largest, largest, cacheCaveat)
	return digest(s, s.At, true) + cacheCaveat, len(longest)
}

// ReadInDigest adds the cache caveat and the seats in digest order. Keep
// pane and model outside the line cut, even when the stage fills its row.
func ReadInDigest(s snapshot.Snapshot, now time.Time) string {
	var b strings.Builder
	b.WriteString(Digest(s, now))
	b.WriteString(cacheCaveat)
	seat := func(a snapshot.Agent) {
		fmt.Fprintf(&b, "%s pane=%s model=%s\n", clean(a.Name),
			cmp.Or(clean(a.PaneID), "unknown"), cmp.Or(clean(a.Model), "unknown"))
	}
	if s.Boss != nil {
		seat(s.Boss.Agent)
	}
	for _, group := range s.Groups {
		for _, a := range group.Agents {
			seat(a)
		}
	}
	return b.String()
}

// digestSeat is one seat's line: the agent herdr detects, or "shell" (A38),
// its ctx, status, rest as Elapsed tells it, item and stage, "(old)" when
// the stage no longer says what the agent does (A42); "–" for what is empty.
func digestSeat(name string, a snapshot.Agent, now time.Time) string {
	or := func(s string) string {
		if s == "" {
			return "–"
		}
		return s
	}
	agent, ctx, stage := or(a.Kind), "–", or(a.Stage)
	if a.Shell {
		agent = "shell"
	}
	if a.Ctx != nil {
		ctx = fmt.Sprintf("%d%%", *a.Ctx)
	}
	if a.StageStale {
		stage = "(old) " + stage
	}
	return fmt.Sprintf(seatRow, "  "+name, agent, ctx, a.Status, or(Elapsed(a.IdleSince, now)), or(a.Item), stage)
}

// DigestBoard previews a peek from the reader's own mark. Sequences span
// projects, so count the posts on this page and those left after it.
func DigestBoard(page daemon.BoardReadResult) string {
	var b strings.Builder
	line := func(format string, args ...any) {
		b.WriteString(cutRunes(clean(fmt.Sprintf(format, args...)), DigestWidth))
		b.WriteByte('\n')
	}
	line("BOARD  %s mark %d · newest %d · %d unread · %d more · no mark moved",
		page.Reader, page.Mark, page.Newest, len(page.Posts)+page.More, page.More)
	for _, p := range page.Posts {
		who := p.Author
		if p.Channel == store.ChannelDaemon {
			who = p.Kind
		}
		line("  %d %s %s  %s", p.Seq, p.Channel, who, p.Body)
	}
	return b.String()
}
