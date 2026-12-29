package workforce

import (
	"context"
	"errors"
	"time"

	"github.com/abanna/herdr-agentisan/internal/jev"
	"github.com/abanna/herdr-agentisan/internal/routing"
	"github.com/abanna/herdr-agentisan/internal/settings"
)

// JevAsker asks Jev with the key from an env file: jev.Asker, which the
// daemon gives the service (A57).
type JevAsker interface {
	Ask(ctx context.Context, envFile string, body []byte, timeout time.Duration) (jev.Answer, error)
}

// keyError is a failure to get Jev's key as routing reads it: ErrJevKey, in
// the failure's own words, which never hold the key.
type keyError struct{ error }

func (keyError) Is(target error) bool { return target == routing.ErrJevKey }

const jevDeliveryUnknown = "Jev request attempted, delivery unknown"

// askJev applies the answer or fallback and reports the request's status.
// An empty status means no request went out, even if Ask tried to read a key.
func (s *Service) askJev(ctx context.Context, p *settings.Profile, policy routing.Policy, d routing.Decision, task *routing.Task) (routing.Decision, string) {
	body, err := policy.JevRequest(task)
	if err != nil {
		return policy.ApplyJev(d, "", nil, err), ""
	}
	envFile, err := p.JevEnvFile(s.LookupEnv)
	if err != nil {
		return policy.ApplyJev(d, "", nil, keyError{err}), ""
	}
	ans, err := s.Jev.Ask(ctx, envFile, body, policy.JevTimeout())
	switch {
	case errors.Is(err, jev.ErrCall):
		return policy.ApplyJev(d, "", nil, err), jevDeliveryUnknown
	case errors.Is(err, jev.ErrNoKey):
		return policy.ApplyJev(d, "", nil, keyError{err}), ""
	}
	return policy.ApplyJev(d, ans.Model, ans.Answers, err), "Jev request sent"
}
