package bus

import "context"

func (b *Bus) TestSettle(ctx context.Context, s settlement, n uint64, r Result, err error, f Fail) error {
	return b.settle(ctx, delivery{s, "test", n, 1}, r, err, f)
}
