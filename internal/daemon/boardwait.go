package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/store"
)

// stillPlaced places a wait's caller again before it answers with counts or a
// timeout, since its pane may have changed project or lost the boss's name
// meanwhile (#359): one now placed otherwise, or nowhere, is not allowed. The
// daemon's stop or a later wait that came by then ends it first. Where the
// caller cannot be placed, or not in time to answer inside the op's budget,
// the wait answers (#365), except when its terminal is unconfirmed (#427).
func (b *board) stillPlaced(ctx context.Context, who boardCaller, gone <-chan struct{}) error {
	end, _ := ctx.Deadline() // every op has one
	probe, cancel := context.WithDeadline(ctx, end.Add(-ioTimeout/2))
	defer cancel()
	now, err := b.place(probe, peerFrom(ctx))
	if ctx.Err() != nil {
		return ErrStopping
	}
	select {
	case <-gone:
		return ErrSuperseded
	default:
	}
	if err == nil && now != who {
		err = ErrNotAllowed
	}
	if errors.Is(err, ErrNotAllowed) || errors.Is(err, errBoardTerminal) {
		return fmt.Errorf("the caller's place changed during the wait: %w", err)
	}
	return nil
}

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
		if err == nil && now != who {
			err = ErrNotAllowed
		}
		// A later wait takes precedence over the old pane's refusal (#394).
		if errors.Is(err, ErrNotAllowed) || errors.Is(err, errBoardTerminal) {
			select {
			case <-gone:
				return BoardStateResult{}, ErrSuperseded
			default:
			}
		}
		if err != nil {
			return BoardStateResult{}, err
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
	if err := b.stillPlaced(ctx, who, gone); err != nil {
		return BoardStateResult{}, err
	}
	st, err := b.state(ctx, who)
	st.TimedOut = true
	return st, err
}
