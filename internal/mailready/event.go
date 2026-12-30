// Package mailready defines the v1 reminder to reread a mailbox.
package mailready

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"

	"github.com/abanna/herdr-agentisan/internal/bus"
	v1 "github.com/abanna/herdr-agentisan/internal/mailready/aworkforce/mail/v1"
)

// ErrInvalid indicates an incomplete or inconsistent notification.
var ErrInvalid = errors.New("invalid mail notification")

const prefix = "aw.mail.v1.ready."

// Config gives a single durable reader all v1 notifications.
func Config(dir string) bus.Config {
	return bus.Config{Dir: dir, Stream: "MAIL_READY_V1", Filter: prefix + "*.*.*", Durable: "ready_v1"}
}

// Ref identifies a database record. Generation belongs to the mailbox
// and survives a handoff. No session identity participates in routing.
type Ref struct {
	EventID, Project, Worker, Message string
	Generation                        int64
}

func (r Ref) valid() bool {
	for _, id := range []string{r.EventID, r.Project, r.Worker, r.Message} {
		if id == "" || len(id) > 128 || !utf8.ValidString(id) || strings.ContainsAny(id, " \t\r\n\x00") {
			return false
		}
	}
	return r.Generation >= 0
}

func (r Ref) subject() string {
	token := base64.RawURLEncoding.EncodeToString
	return prefix + token([]byte(r.Project)) + "." + token([]byte(r.Worker)) + "." + strconv.FormatInt(r.Generation, 10)
}

// Encode serializes the notification once, before committing the intent.
func Encode(ctx context.Context, r Ref) (bus.Event, error) {
	e := bus.Event{ID: r.EventID, Subject: r.subject(), Traceparent: bus.Parent(ctx)}
	if !r.valid() || !e.Valid() {
		return bus.Event{}, ErrInvalid
	}
	msg := &v1.MailReady{EventId: r.EventID, ProjectId: r.Project, WorkerId: r.Worker, Generation: r.Generation, MessageId: r.Message}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		msg.TraceId = sc.TraceID().String()
	}
	data, err := proto.Marshal(msg)
	if err != nil {
		return bus.Event{}, fmt.Errorf("%w: encode: %w", ErrInvalid, err)
	}
	e.Data = data
	return e, nil
}

// Decode verifies the subject, payload and envelope agree. A successful
// decode still requires a fresh check of the authoritative record.
func Decode(e bus.Event) (Ref, error) {
	var m v1.MailReady
	if err := proto.Unmarshal(e.Data, &m); err != nil {
		return Ref{}, fmt.Errorf("%w: decode: %w", ErrInvalid, err)
	}
	r := Ref{EventID: m.EventId, Project: m.ProjectId, Worker: m.WorkerId, Generation: m.Generation, Message: m.MessageId}
	if !e.Valid() || !r.valid() || e.Subject != r.subject() || e.ID != r.EventID {
		return Ref{}, ErrInvalid
	}
	if (e.Traceparent == "" && m.TraceId != "") || (e.Traceparent != "" && m.TraceId != e.Traceparent[3:35]) {
		return Ref{}, ErrInvalid
	}
	return r, nil
}
