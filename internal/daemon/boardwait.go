package daemon

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/store"
)

// Subscribe before each preview. Only a page with no hits is safe to
// acknowledge here. The CLI acknowledges a hit page after printing it.
func (b *board) filtered(ctx context.Context, who boardCaller, skip []string, gone <-chan struct{}, timeout <-chan time.Time) (BoardStateResult, error) {
pages:
	for {
		changed := b.st.BoardChanged()
		page, err := b.peek(ctx, who, nil, false, store.MaxBoardRead)
		if err != nil {
			return BoardStateResult{}, err
		}
		if len(page.Posts) == 0 {
			select {
			case <-changed:
				continue
			case <-ctx.Done():
				return BoardStateResult{}, ErrStopping
			case <-gone:
				return BoardStateResult{}, ErrSuperseded
			case <-timeout:
				break pages
			}
		}
		now, err := b.place(ctx, peerFrom(ctx))
		if err != nil {
			return BoardStateResult{}, err
		}
		if now != who {
			return BoardStateResult{}, ErrNotAllowed
		}
		through := page.Posts[len(page.Posts)-1].Seq
		unread := len(page.Posts) + page.More
		hits := slices.DeleteFunc(page.Posts, func(p BoardPostView) bool {
			return p.Channel == store.ChannelDaemon && p.AuthorKind == store.Daemon.Kind && p.Author == store.Daemon.ID && notice.Routine(skip, p.Kind, p.Body)
		})
		select {
		case <-ctx.Done():
			return BoardStateResult{}, ErrStopping
		case <-gone:
			return BoardStateResult{}, ErrSuperseded
		case <-timeout:
			break pages
		default:
		}
		if len(hits) != 0 {
			return BoardStateResult{Project: who.Project, Reader: who.Reader, Mark: page.Mark, Newest: page.Newest, Unread: unread, Posts: hits, Through: through, More: &page.More}, nil
		}
		if _, err := b.st.MarkSeen(ctx, who.Project, who.Reader, through); err != nil {
			return BoardStateResult{}, fmt.Errorf("mark routine page seen: %w", err)
		}
	}
	st, err := b.state(ctx, who)
	st.TimedOut = true
	return st, err
}
