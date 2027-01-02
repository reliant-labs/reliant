// Copyright (c) 2027 Reliant Labs
package trigger

import (
	"context"
	"encoding/json"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// providerAnswers is what the integrations answered while an activation was
// prepared, for the transaction that applies it.
//
// Asking an integration can renew the connection's token, and the provider
// then no longer accepts the one before. Renewed inside ManageActivation's
// transaction, the new token is lost when that transaction rolls back or runs
// again, and the connection has to be signed in again. So ManageActivation
// asks before it opens the transaction, where a renewal commits on its own,
// and the transaction only reads the answers.
//
// An answer holds while the owner's connections have not changed since it was
// asked for: under the transaction's locks, and again on each of its attempts,
// they must be the version they were before that. One that is missing
// or outdated refuses the change; it is never asked for again there, and the
// check is never skipped. Only the owner's personal connections count, as only
// they are asked through. Where the control plane holds the token (hosted
// GitHub) there may be none: the answer is then bound to the integration and
// the person alone, and a connection added since still refuses it. A checker
// that answers from a cache of its own (Options) can be as old as that cache.
type providerAnswers struct {
	// applying says the transaction is open: answers are read, not asked for.
	applying bool
	// versions are the owner's connections to each integration, as they were
	// before it was first asked.
	versions map[accessRefreshKey]string
	access   map[accessRefreshKey]bool
	values   map[string]valueAnswer
}

type valueAnswer struct {
	result ValueCheckResult
	err    error
}

type providerAnswersKey struct{}

func withProviderAnswers(ctx context.Context, a *providerAnswers) context.Context {
	return context.WithValue(ctx, providerAnswersKey{}, a)
}

func providerAnswersFrom(ctx context.Context) *providerAnswers {
	a, _ := ctx.Value(providerAnswersKey{}).(*providerAnswers)
	return a
}

// applyingActivation reports whether ctx is ManageActivation's transaction,
// in which no integration or AI account may be asked anything.
func applyingActivation(ctx context.Context) bool {
	a := providerAnswersFrom(ctx)
	return a != nil && a.applying
}

// errActivationOutdated refuses a change whose answers no longer hold.
func errActivationOutdated() error {
	return tools.RefuseActivation(tools.ActivationOutdatedMessage, svcerr.Aborted(tools.ActivationOutdatedMessage))
}

// maxActivationPreparations bounds preparing again after the connections
// changed: a renewal by the preparation itself is such a change, and happens
// once, as the next preparation finds a token that is not due.
const maxActivationPreparations = 3

// askProviders prepares the activation as its preview did, for the answers of
// its integrations. What the preparation decides is not kept: the transaction
// decides it again under its locks.
func (s *Service) askProviders(ctx context.Context, user, operation string, p tools.ActivationParams) (*providerAnswers, error) {
	if ownRowOperation(operation) {
		return &providerAnswers{applying: true}, nil
	}
	for range maxActivationPreparations {
		a := &providerAnswers{versions: map[accessRefreshKey]string{}, access: map[accessRefreshKey]bool{}, values: map[string]valueAnswer{}}
		if _, _, _, err := s.prepareAgentActivation(withProviderAnswers(ctx, a), user, operation, p); err != nil {
			return nil, err
		}
		current := true
		for key, version := range a.versions {
			now, err := s.connectionsVersion(ctx, key)
			if err != nil {
				return nil, err
			}
			current = current && now == version
		}
		if current {
			a.applying = true
			return a, nil
		}
	}
	return nil, errActivationOutdated()
}

func (s *Service) connectionsVersion(ctx context.Context, key accessRefreshKey) (string, error) {
	version, err := s.deps.Repo.ConnectionsVersion(ctx, key.userID, key.integration)
	if err != nil {
		return "", svcerr.WrapOr(err, svcerr.Internal("failed to read connections"))
	}
	return version, nil
}

// bind notes the version of key's connections before the integration is
// asked, or, while applying, refuses when it is no longer that one.
func (s *Service) bind(ctx context.Context, a *providerAnswers, key accessRefreshKey) error {
	before, asked := a.versions[key]
	if asked && !a.applying {
		return nil
	}
	now, err := s.connectionsVersion(ctx, key)
	if err != nil {
		return err
	}
	if !a.applying {
		a.versions[key] = now
		return nil
	}
	if now != before {
		return errActivationOutdated()
	}
	return nil
}

// refreshAccess runs refresh for key and returns its error as asked. outdated
// is the refusal of an answer that is missing or no longer holds.
func (s *Service) refreshAccess(ctx context.Context, a *providerAnswers, key accessRefreshKey, refresh func() error) (asked, outdated error) {
	if err := s.bind(ctx, a, key); err != nil {
		return nil, err
	}
	if a.access[key] {
		return nil, nil
	}
	if a.applying {
		return nil, errActivationOutdated()
	}
	// A failure ends the preparation, so only a success is ever applied.
	err := refresh()
	a.access[key] = err == nil
	return err, nil
}

// checkValues is Options.CheckValues, answered from ctx's providerAnswers
// when it has them; outdated is as refreshAccess's.
func (s *Service) checkValues(ctx context.Context, integration string, check ValueCheck) (answer valueAnswer, outdated error) {
	a := providerAnswersFrom(ctx)
	if a == nil {
		answer.result, answer.err = s.deps.Options.CheckValues(ctx, check)
		return answer, nil
	}
	if err := s.bind(ctx, a, accessRefreshKey{integration: integration, userID: check.UserID}); err != nil {
		return valueAnswer{}, err
	}
	question, err := json.Marshal(check)
	if err != nil {
		return valueAnswer{}, svcerr.WrapOr(err, svcerr.Internal("failed to read the activation's params"))
	}
	answer, ok := a.values[string(question)]
	if ok {
		return answer, nil
	}
	if a.applying {
		return valueAnswer{}, errActivationOutdated()
	}
	answer.result, answer.err = s.deps.Options.CheckValues(ctx, check)
	a.values[string(question)] = answer
	return answer, nil
}
