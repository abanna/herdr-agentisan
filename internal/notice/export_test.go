package notice

import "strings"

// AckSlots counts the callback positions that accompany a batcher's message.
func AckSlots(m Message) int { return len(m.acks) }

// Body is the message as one text: a line saying how many notices were cut,
// when any were, then one line per notice.
func (m Message) Body() string {
	lines := m.Lines
	if m.Dropped > 0 {
		lines = append([]string{droppedLine(m.Dropped)}, lines...)
	}
	return strings.Join(lines, "\n")
}
