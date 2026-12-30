// Copyright (c) 2025 Reliant Labs

// Package credwire builds the credential source integration actions
// authenticate with: saved connections, plus the delegated brokers a
// deployment registers. The worker (a run's actions) and the API server (a
// user's pickers) both build it here, so they cannot disagree about which
// integrations a control plane backs.
//
// When a control plane is configured, the GitHub broker is registered under
// ghdelegated.BrokerID, which the `github` manifest's delegated method names,
// and the Reliant Cloud broker under reliantcloud.BrokerID, which the
// `reliant_cloud` manifest's does (its read actions, as the run's owner, with
// a short-lived token minted through control-plane's MintForUser, sent only
// to that control plane). Self-hosted
// registers none: `github` is a saved connection (reliant's own OAuth app or a
// pasted token), and so is `reliant_cloud`.
//
// A control-plane URL without INTERNAL_SERVICE_SECRET is a boot error, never a
// silent fall-back to the self-hosted provider: hosted users' GitHub tokens
// live at control-plane, so falling back would answer "not connected" for
// every one of them.
//
//forge:exclude-contract: wiring only; the interfaces it assembles live in connauth and ghdelegated
package credwire

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/gitcredentialclient"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/ghdelegated"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
)

// New builds the credential source over resolver (nil answers every request
// with a FailedPrecondition) and the brokers cp implies.
func New(resolver *connections.Resolver, cfg *configv1.ControlPlaneConfig) (connauth.Service, error) {
	cp := controlplane.EndpointFrom(cfg)
	var deps connauth.Deps
	if resolver != nil {
		deps.Resolver = resolver
	}
	if !cp.Hosted() {
		return connauth.NewInstrumented(deps), nil
	}
	secret := cp.InternalServiceSecret
	if secret == "" {
		return nil, errors.New("integrations: RELIANT_CONTROL_PLANE_URL is set but INTERNAL_SERVICE_SECRET is not; " +
			"hosted GitHub tokens come from control-plane and cannot be fetched unauthenticated")
	}
	brokers := connauth.NewBrokers()
	client := gitcredentialclient.NewInstrumented(gitcredentialclient.Deps{
		ControlPlane: cfg,
		Sign:         func() (string, error) { return auth.SignInternalServiceToken(secret) },
	})
	broker := ghdelegated.NewInstrumented(ghdelegated.Deps{Tokens: client, Installations: client, Logger: slog.Default().With("component", "ghdelegated")})
	if err := brokers.Register(ghdelegated.BrokerID, broker); err != nil {
		return nil, fmt.Errorf("integrations: %w", err)
	}
	if rc, err := reliantCloudBroker(cfg, secret); err != nil {
		// The reads fall back to saved connections, as self-hosted; the
		// api-server reports the broker unavailable by the same rule.
		slog.Default().Warn("integrations: Reliant Cloud reads are not delegated", "reason", err.Error())
	} else if err := brokers.Register(reliantcloud.BrokerID, rc); err != nil {
		return nil, fmt.Errorf("integrations: %w", err)
	}
	deps.Broker = brokers.Get
	return connauth.NewInstrumented(deps), nil
}

// reliantCloudBroker is the reliant_cloud read actions' broker: the run
// owner's token, minted through control-plane's AccessTokenInternalService
// with the internal-service secret, as the token authority mints every other,
// and sent only to that same control plane (ControlPlaneConfig.url), so each
// env's reads reach its own control plane. An error is a deployment that
// cannot run it (reliantcloud.BrokerAvailable).
func reliantCloudBroker(cfg *configv1.ControlPlaneConfig, secret string) (*reliantcloud.Broker, error) {
	cp := controlplane.EndpointFrom(cfg)
	if ok, why := reliantcloud.BrokerAvailable(cp.URL, secret); !ok {
		return nil, errors.New(why)
	}
	client := accesstokenclient.NewInstrumented(accesstokenclient.Deps{
		BaseURL: cp.URL,
		Sign:    func() (string, error) { return auth.SignInternalServiceToken(secret) },
	})
	log := slog.Default().With("component", "reliantcloud-broker")
	return reliantcloud.NewBroker(reliantcloud.BrokerDeps{
		Tokens:          reliantcloud.NewBrokerMinter(client, reliantCloudTokenName("reads"), log),
		VulnTokens:      reliantcloud.NewVulnMinter(client, reliantCloudTokenName("vulnerability reads"), log),
		Orgs:            client,
		ControlPlaneURL: cp.URL,
		Logger:          log,
	})
}

// reliantCloudTokenName names this process's minted Reliant Cloud tokens of
// one kind. Each mint rotates the (user, org)'s live token of the same name, so
// the host (the pod) is in it, and the kind: neither two workers nor a worker's
// two kinds revoke each other's tokens.
func reliantCloudTokenName(kind string) string {
	host, err := os.Hostname()
	if host = strings.TrimSpace(host); err != nil || host == "" {
		return "Reliant Cloud " + kind + " (server)"
	}
	const maxHost = 64
	if len(host) > maxHost {
		host = host[:maxHost]
	}
	return "Reliant Cloud " + kind + " (" + host + ")"
}
