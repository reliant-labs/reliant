// Copyright (c) 2026 Reliant Labs

package endusers

import (
	"context"
	"encoding/base64"
	"fmt"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The bounds of an end user (engine_end_users' CHECKs are the backstop).
const (
	MaxExternalIDLen  = 256
	MaxDisplayNameLen = 256
	MaxMetadataKeys   = 16
	MaxMetadataLen    = 256
	// DefaultPageSize and MaxPageSize bound List.
	DefaultPageSize = 50
	MaxPageSize     = 200
)

type service struct {
	store Store
	newID func() string
}

// New returns the Service over deps.Store.
//
// forge:constructor
func New(deps Deps) Service {
	newID := deps.NewID
	if newID == nil {
		newID = uuid.NewString
	}
	return &service{store: deps.Store, newID: newID}
}

// Resolve implements Service: an insert that does nothing when the end user
// exists, then the read of whichever row won.
func (s *service) Resolve(ctx context.Context, orgID, externalID string) (*core.EndUser, error) {
	if s.store == nil {
		return nil, svcerr.Unavailable("end-user store is not configured")
	}
	if err := ValidateExternalID(externalID); err != nil {
		return nil, err
	}
	if orgID == "" {
		return nil, svcerr.FailedPrecondition("an end user belongs to an organization, and the caller acts in none")
	}
	if _, err := s.store.InsertEngineEndUserIfAbsent(ctx, &core.EndUser{ID: s.newID(), OrgID: orgID, ExternalID: externalID}); err != nil {
		return nil, err
	}
	return s.store.GetEngineEndUserByExternalID(ctx, orgID, externalID)
}

// Upsert implements Service.
func (s *service) Upsert(ctx context.Context, orgID string, in Upsert) (*core.EndUser, bool, error) {
	if s.store == nil {
		return nil, false, svcerr.Unavailable("end-user store is not configured")
	}
	if err := ValidateExternalID(in.ExternalID); err != nil {
		return nil, false, err
	}
	if in.DisplayName != nil && utf8.RuneCountInString(*in.DisplayName) > MaxDisplayNameLen {
		return nil, false, svcerr.InvalidArgument(fmt.Sprintf("display_name is at most %d characters", MaxDisplayNameLen))
	}
	if err := ValidateMetadata(in.Metadata); err != nil {
		return nil, false, err
	}
	if orgID == "" {
		return nil, false, svcerr.FailedPrecondition("an end user belongs to an organization, and the caller acts in none")
	}
	return s.store.UpsertEngineEndUser(ctx, &core.EndUser{ID: s.newID(), OrgID: orgID, ExternalID: in.ExternalID,
		DisplayName: in.DisplayName, Metadata: in.Metadata})
}

// Get implements Service.
func (s *service) Get(ctx context.Context, orgID, id string) (*core.EndUser, error) {
	if s.store == nil {
		return nil, svcerr.Unavailable("end-user store is not configured")
	}
	return s.store.GetEngineEndUserInOrg(ctx, orgID, id)
}

// GetByExternalID implements Service.
func (s *service) GetByExternalID(ctx context.Context, orgID, externalID string) (*core.EndUser, error) {
	if s.store == nil {
		return nil, svcerr.Unavailable("end-user store is not configured")
	}
	return s.store.GetEngineEndUserByExternalID(ctx, orgID, externalID)
}

// List implements Service. The page token is the last listed external id,
// opaque to the caller.
func (s *service) List(ctx context.Context, orgID string, pageSize int, pageToken string) ([]*core.EndUser, string, error) {
	if s.store == nil {
		return nil, "", svcerr.Unavailable("end-user store is not configured")
	}
	switch {
	case pageSize < 0 || pageSize > MaxPageSize:
		return nil, "", svcerr.InvalidArgument(fmt.Sprintf("page_size is 0 to %d", MaxPageSize))
	case pageSize == 0:
		pageSize = DefaultPageSize
	}
	after := ""
	if pageToken != "" {
		raw, err := base64.RawURLEncoding.DecodeString(pageToken)
		if err != nil || len(raw) == 0 {
			return nil, "", svcerr.InvalidArgument("invalid page_token")
		}
		after = string(raw)
	}
	rows, err := s.store.ListEngineEndUsersPage(ctx, orgID, after, pageSize+1)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(rows) > pageSize {
		rows = rows[:pageSize]
		next = base64.RawURLEncoding.EncodeToString([]byte(rows[len(rows)-1].ExternalID))
	}
	return rows, next, nil
}

// Delete implements Service.
func (s *service) Delete(ctx context.Context, orgID, id string) (bool, error) {
	if s.store == nil {
		return false, svcerr.Unavailable("end-user store is not configured")
	}
	return s.store.DeleteEngineEndUserInOrg(ctx, orgID, id)
}

// ValidateExternalID refuses a blank or over-long external id
// (InvalidArgument).
func ValidateExternalID(externalID string) error {
	if externalID == "" {
		return svcerr.InvalidArgument("external_id is required")
	}
	if utf8.RuneCountInString(externalID) > MaxExternalIDLen {
		return svcerr.InvalidArgument(fmt.Sprintf("external_id is at most %d characters", MaxExternalIDLen))
	}
	return nil
}

// ValidateMetadata refuses metadata over its bounds: at most MaxMetadataKeys
// keys, each a non-empty key and a value of at most MaxMetadataLen characters
// (InvalidArgument). It is a tag map, not a security boundary: the bound only
// keeps it a tag map.
func ValidateMetadata(md map[string]string) error {
	if len(md) > MaxMetadataKeys {
		return svcerr.InvalidArgument(fmt.Sprintf("metadata has at most %d keys", MaxMetadataKeys))
	}
	for k, v := range md {
		switch {
		case k == "":
			return svcerr.InvalidArgument("a metadata key cannot be empty")
		case utf8.RuneCountInString(k) > MaxMetadataLen:
			return svcerr.InvalidArgument(fmt.Sprintf("a metadata key is at most %d characters", MaxMetadataLen))
		case utf8.RuneCountInString(v) > MaxMetadataLen:
			return svcerr.InvalidArgument(fmt.Sprintf("a metadata value is at most %d characters", MaxMetadataLen))
		}
	}
	return nil
}

// Shredder destroys an end user's sealed data when the end user is deleted.
// It is slice 2's seam (dev-docs/design/reliant-engine.md §4.2): per-end-user
// OAuth connections are sealed under a vault TenantEndUser
// (internal/vault/vault.go), and DeleteEndUser crypto-shreds that tenant's
// DEK. Slice 1 seals nothing per end user (connections are org-level), so
// NoShred is the only implementation today.
type Shredder interface {
	// ShredEndUser destroys every key sealing endUserID's data in orgID.
	// Idempotent: an end user with nothing sealed is no error.
	ShredEndUser(ctx context.Context, orgID, endUserID string) error
}

// NoShred is the Shredder of a deployment that seals nothing per end user:
// slice 1, where connections are the org's.
type NoShred struct{}

// ShredEndUser implements Shredder: there is nothing to destroy.
func (NoShred) ShredEndUser(context.Context, string, string) error { return nil }
