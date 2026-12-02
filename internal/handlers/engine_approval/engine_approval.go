package engine_approval

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"time"

	"buf.build/go/protovalidate"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/store"
)

// admit is every rpc's first step: the caller, and the org it acts in, which
// must hold Reliant Engine. It fails closed like engine_run's: no org, an org
// without the grant, a deployment with no orgs, and a grant that cannot be
// read are all refused.
func (s *Service) admit(ctx context.Context) (userID, orgID string, err error) {
	userID = auth.MustGetUserID(ctx)
	if s.deps.Orgs == nil {
		return "", "", notEnabled()
	}
	orgID, err = s.deps.Orgs.ActingOrg(ctx, userID, "")
	if err != nil {
		return "", "", err
	}
	if orgID == "" {
		return "", "", notEnabled()
	}
	if err := s.deps.Gate.RequireEngine(ctx, orgID); err != nil {
		return "", "", err
	}
	return userID, orgID, nil
}

// notEnabled is the refusal of an org without Reliant Engine.
func notEnabled() error {
	return svcerr.WithReason(svcerr.PermissionDenied(
		"Reliant Engine is not enabled for this organization; it is available by request"),
		errreason.EngineNotEnabled)
}

// validate enforces msg's buf.validate rules, the bounds its proto declares
// (no interceptor enforces them on this server).
func validate(msg proto.Message) error {
	if err := protovalidate.Validate(msg); err != nil {
		return svcerr.InvalidArgument(err.Error())
	}
	return nil
}

// pageToken is ListPending's opaque keyset cursor.
type pageToken struct {
	CreatedAt time.Time `json:"c"`
	ID        string    `json:"i"`
}

func encodePageToken(c store.EnginePendingCursor) string {
	b, _ := json.Marshal(pageToken{CreatedAt: c.CreatedAt.UTC(), ID: c.ID})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodePageToken(s string) (*store.EnginePendingCursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, false
	}
	var t pageToken
	if err := json.Unmarshal(b, &t); err != nil || t.ID == "" || t.CreatedAt.IsZero() {
		return nil, false
	}
	return &store.EnginePendingCursor{CreatedAt: t.CreatedAt, ID: t.ID}, true
}
