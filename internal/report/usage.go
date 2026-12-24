package report

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// UsageKey is the pane token holding what Claude's statusline says of the
// session beside its model (#280): four words, "-" for each not reported, as
// in "high off 23@1738425600 41@1738857600": effort.level, fast_mode, then
// the 5 hour and 7 day rate limits as used percentage @ reset, Unix seconds.
// It is set only with the model, whose model_at dates it, and cleared by
// every other report, a Codex's included.
const UsageKey = "usage"

// maxWord bounds one word of a token, whose names are Claude's to add to.
const maxWord = 24

// maxReset is 9999-12-31T23:59:59Z, the last second JSON can hold: one reset
// time past it, as in milliseconds, would stop the whole team's snapshot.
const maxReset = 253402300799

// usageOf is the usage token for a statusline's three fields. Each is read
// alone and loosely, as modelOf reads the model: one whose shape changed is
// not reported, and never silences ctx. With none of them it is "", which
// clears the key.
func usageOf(effort, fast, limits json.RawMessage) string {
	out := []string{"-", "-", "-", "-"}
	var e struct {
		Level string `json:"level"`
	}
	if json.Unmarshal(effort, &e) == nil && validWord(e.Level) {
		out[0] = e.Level
	}
	var on *bool
	if json.Unmarshal(fast, &on) == nil && on != nil {
		out[1] = "off"
		if *on {
			out[1] = "on"
		}
	}
	var windows map[string]json.RawMessage
	if json.Unmarshal(limits, &windows) == nil {
		out[2], out[3] = limitWord(windows["five_hour"]), limitWord(windows["seven_day"])
	}
	if token := strings.Join(out, " "); token != "- - - -" {
		return token
	}
	return ""
}

// limitWord is one rate limit window as "23@1738425600", or "-" when it is
// absent or not a percentage from 0 to 100 with a reset time up to maxReset.
func limitWord(raw json.RawMessage) string {
	var w struct {
		Used   *float64 `json:"used_percentage"`
		Resets int64    `json:"resets_at"`
	}
	if json.Unmarshal(raw, &w) != nil || w.Used == nil || *w.Used < 0 || *w.Used > 100 || w.Resets <= 0 || w.Resets > maxReset {
		return "-"
	}
	return strconv.Itoa(int(math.Round(*w.Used))) + "@" + strconv.FormatInt(w.Resets, 10)
}

// validWord reports whether s can stand as one word of the token.
func validWord(s string) bool {
	return s != "-" && len(s) <= maxWord && ValidModel(s) != "" && !strings.Contains(s, " ")
}

// ParseUsage reads a usage token as usageOf writes it; nil for anything else.
func ParseUsage(v string) *snapshot.Usage {
	words := strings.Split(v, " ")
	if len(words) != 4 {
		return nil
	}
	u := &snapshot.Usage{FiveHour: parseLimit(words[2]), SevenDay: parseLimit(words[3])}
	if validWord(words[0]) {
		u.Effort = words[0]
	}
	if words[1] == "on" || words[1] == "off" {
		on := words[1] == "on"
		u.Fast = &on
	}
	return u
}

// parseLimit reads a limitWord; nil for "-" and anything else.
func parseLimit(word string) *snapshot.Limit {
	used, resets, _ := strings.Cut(word, "@")
	n, err := strconv.Atoi(used)
	at, ok := ParseStageAt(resets) // canonical Unix seconds
	if err != nil || !ok || n < 0 || n > 100 || at.Unix() > maxReset {
		return nil
	}
	return &snapshot.Limit{Used: n, ResetsAt: at.UTC()}
}

// CodexWeekKey carries rounded use@reset seconds@event milliseconds.
const CodexWeekKey = "codex_week"

// latestWeek reads independently of info. Never fall back to an older
// Codex window when the latest Codex count omits it or changes shape.
func latestWeek(tail []byte, now time.Time) string {
	var newest time.Time
	var primary, secondary json.RawMessage
	for line := range bytes.Lines(tail) {
		if !bytes.Contains(line, []byte(`"token_count"`)) {
			continue
		}
		var ev struct {
			Timestamp time.Time
			Type      string
			Payload   struct {
				Type   string
				Limits struct {
					ID                 string `json:"limit_id"`
					Primary, Secondary json.RawMessage
				} `json:"rate_limits"`
			}
		}
		if json.Unmarshal(line, &ev) != nil || ev.Type != "event_msg" || ev.Payload.Type != "token_count" || ev.Payload.Limits.ID != codexAgent {
			continue
		}
		// A replay can arrive last. Only equal timestamps use file order.
		if ev.Timestamp.Before(newest) {
			continue
		}
		newest = ev.Timestamp
		primary, secondary = ev.Payload.Limits.Primary, ev.Payload.Limits.Secondary
	}
	if newest.IsZero() || newest.After(now) {
		return ""
	}
	for _, raw := range []json.RawMessage{primary, secondary} {
		var w struct {
			Used    *float64 `json:"used_percent"`
			Minutes int      `json:"window_minutes"`
			Reset   int64    `json:"resets_at"`
		}
		if json.Unmarshal(raw, &w) != nil || w.Minutes != 10080 || w.Used == nil || *w.Used < 0 || *w.Used > 100 {
			continue
		}
		token := strconv.Itoa(int(math.Round(*w.Used))) + "@" + strconv.FormatInt(w.Reset, 10) + "@" + FormatModelAt(newest)
		if ParseCodexWeek(token).ValidAt(now) {
			return token
		}
	}
	return ""
}

// ParseCodexWeek reads a CodexWeekKey token, or the zero value on malformed input.
func ParseCodexWeek(token string) snapshot.Week {
	i := strings.LastIndexByte(token, '@')
	if i < 0 {
		return snapshot.Week{}
	}
	limit := parseLimit(token[:i])
	at, ok := ParseModelAt(token[i+1:])
	if !ok || limit == nil {
		return snapshot.Week{}
	}
	return snapshot.Week{Limit: *limit, ReportedAt: at.UTC()}
}
