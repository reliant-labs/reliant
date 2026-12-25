// Copyright (c) 2026 Reliant Labs

package email

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
)

// SendAsAction is the catalog action SendAsReader lists a mailbox's send-as
// addresses with.
const SendAsAction = "gmail/sendas.list@1"

// MemberReads is the credential source for a person's reads in an org, with
// no run: their own connection, or one of the org's they name, read-only
// (connauth.NewMemberReads). None named is their own default, never the
// org's.
type MemberReads func(userID, orgID string) httpaction.CredentialSource

// SendAsDeps are SendAsReader's collaborators.
type SendAsDeps struct {
	// Runner runs the catalog action. *httpaction.Runner satisfies it.
	// Required.
	Runner writeledger.Runner
	// Credentials authenticates the list as the person asking. Required.
	Credentials MemberReads
	// Catalog resolves SendAsAction; nil is the builtin catalog.
	Catalog ActionCatalog
}

// SendAsReader lists what a person's Gmail connection, their own or their
// org's, can send as (gmail/sendas.list@1). It implements gtm.SendAs.
type SendAsReader struct {
	runner writeledger.Runner
	creds  MemberReads
	action *catalog.Action
}

var _ gtm.SendAs = (*SendAsReader)(nil)

// NewSendAsReader builds the reader. A missing runner or credential source is
// an error: the list is only ever read as the person asking.
func NewSendAsReader(deps SendAsDeps) (*SendAsReader, error) {
	if deps.Runner == nil || deps.Credentials == nil {
		return nil, errors.New("email: a runner and a credential source are required to list send-as addresses")
	}
	c := deps.Catalog
	if c == nil {
		builtin, err := catalog.Builtin()
		if err != nil {
			return nil, fmt.Errorf("email: load the integrations catalog: %w", err)
		}
		c = builtin
	}
	action, err := c.Resolve(SendAsAction)
	if err != nil {
		return nil, fmt.Errorf("email: %w", err)
	}
	return &SendAsReader{runner: deps.Runner, creds: deps.Credentials, action: action}, nil
}

// ListSendAs implements gtm.SendAs: connectionID ("" the actor's default),
// read-only. A connection that is neither the actor's nor their org's, or
// none usable, is ErrNoGmailAccount.
func (r *SendAsReader) ListSendAs(ctx context.Context, actor gtm.Actor, connectionID string) ([]gtm.SendAsAddress, error) {
	if actor.UserID == "" {
		return nil, ErrNoGmailAccount
	}
	params := map[string]any{}
	if connectionID != "" {
		params[httpaction.ConnectionParam] = connectionID
	}
	res, err := r.runner.RunAuthenticated(ctx, r.action.Manifest, r.action.Spec, params, r.creds(actor.UserID, actor.OrgID), httpaction.CallSite{})
	if err != nil {
		var ce *httpaction.CredentialError
		if errors.As(err, &ce) {
			switch ce.Code {
			case httpaction.CodeFailedPrecondition, httpaction.CodeNeedsReauth, httpaction.CodeNotFound, httpaction.CodeInvalidArgument:
				return nil, svcerr.WithCause(ErrNoGmailAccount, err)
			}
		}
		return nil, svcerr.WithCause(svcerr.Unavailable("could not list the Gmail send-as addresses; try again"), err)
	}
	if res == nil || res.IsError {
		content := ""
		if res != nil {
			content = clip(res.Content, maxErrorContent)
		}
		return nil, svcerr.WithCause(svcerr.Unavailable("Gmail did not list the send-as addresses; try again"), fmt.Errorf("gmail sendas.list: %s", content))
	}
	list, _ := res.Data["send_as"].([]any)
	out := make([]gtm.SendAsAddress, 0, len(list))
	for _, e := range list {
		m, _ := e.(map[string]any)
		addr, _ := m["send_as_email"].(string)
		addr = strings.ToLower(strings.TrimSpace(addr))
		if checkAddress(addr) != nil {
			continue
		}
		name, _ := m["display_name"].(string)
		primary, _ := m["is_primary"].(bool)
		def, _ := m["is_default"].(bool)
		status, _ := m["verification_status"].(string)
		out = append(out, gtm.SendAsAddress{
			Email: addr, DisplayName: name, IsPrimary: primary, IsDefault: def, VerificationStatus: status,
			// Gmail's own rule (gmail's executors): the primary, or an
			// alias whose verification was accepted.
			Sendable: primary || status == "accepted",
		})
	}
	return out, nil
}
