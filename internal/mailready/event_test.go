package mailready_test

import (
	"strings"
	"testing"

	"github.com/abanna/herdr-agentisan/internal/mailready"
	v1 "github.com/abanna/herdr-agentisan/internal/mailready/aworkforce/mail/v1"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestContract(t *testing.T) {
	f := (&v1.MailReady{}).ProtoReflect().Descriptor().Fields()
	require.Equal(t, 6, f.Len())
	for i, key := range []string{"event_id", "project_id", "worker_id", "generation", "message_id", "trace_id"} {
		require.Equal(t, key, string(f.Get(i).Name()))
		require.EqualValues(t, i+1, f.Get(i).Number())
	}
	m := mailready.Ref{EventID: "id", Project: "a.b", Worker: "p-coder-1", Generation: 0, Message: "m"}
	e, err := mailready.Encode(t.Context(), m)
	require.NoError(t, err)
	require.Len(t, strings.Split(e.Subject, "."), 7)
	got, err := mailready.Decode(e)
	require.NoError(t, err)
	require.Equal(t, m, got)
	e.Subject += ".x"
	_, err = mailready.Decode(e)
	require.Error(t, err)
	cfg := mailready.Config(t.TempDir())
	require.Equal(t, "ready_v1", cfg.Durable)
	require.Equal(t, "aw.mail.v1.ready.*.*.*", cfg.Filter)
}

func TestIdentity(t *testing.T) {
	r := mailready.Ref{EventID: "event", Project: "p", Worker: "one", Generation: 7, Message: "m"}
	e, err := mailready.Encode(t.Context(), r)
	require.NoError(t, err)
	handoff, err := mailready.Encode(t.Context(), r)
	require.NoError(t, err)
	require.Equal(t, e, handoff)
	r.Generation++
	next, err := mailready.Encode(t.Context(), r)
	require.NoError(t, err)
	require.NotEqual(t, e.Subject, next.Subject)
	next.Subject = e.Subject
	_, err = mailready.Decode(next)
	require.ErrorIs(t, err, mailready.ErrInvalid)
	for _, field := range []string{"text", "body", "sender", "reason", "credential", "reader", "binding_revision", "pane", "provider"} {
		require.Nil(t, (&v1.MailReady{}).ProtoReflect().Descriptor().Fields().ByName(protoreflect.Name(field)))
	}
	for _, s := range []string{"", "a b", "\xff", strings.Repeat("a", 129)} {
		r.Worker = s
		_, err = mailready.Encode(t.Context(), r)
		require.ErrorIs(t, err, mailready.ErrInvalid)
	}
	r.Worker = "one"
	r.Generation = -1
	_, err = mailready.Encode(t.Context(), r)
	require.ErrorIs(t, err, mailready.ErrInvalid)
	e.ID = "other"
	_, err = mailready.Decode(e)
	require.ErrorIs(t, err, mailready.ErrInvalid)
	e.Data = []byte{0xff}
	_, err = mailready.Decode(e)
	require.ErrorIs(t, err, mailready.ErrInvalid)
}

func TestTrace(t *testing.T) {
	ctx := trace.ContextWithSpanContext(t.Context(), trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}}))
	r := mailready.Ref{EventID: "event", Project: "p", Worker: "one", Generation: 7, Message: "m"}
	e, err := mailready.Encode(ctx, r)
	require.NoError(t, err)
	got, err := mailready.Decode(e)
	require.NoError(t, err)
	require.Equal(t, r, got)
	e.Traceparent = ""
	_, err = mailready.Decode(e)
	require.ErrorIs(t, err, mailready.ErrInvalid)
}
