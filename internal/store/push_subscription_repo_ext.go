// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for PushSubscription (push_subscriptions): the browsers
// a person gets push notifications in. Every query but the sender's own marks
// takes the person and touches only their rows.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// PushSubscriptionExtra carries fields on PushSubscription that are NOT columns — computed
// values, transient state, anything derived rather than stored. PushSubscription is
// embedded on PushSubscriptionExtra (see push_subscription_orm.go), so a field added here is a field on
// every PushSubscription value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type PushSubscriptionExtra struct {
}

var errNoPushUser = errors.New("user_id cannot be empty")

func pushDeviceToCore(r *PushSubscription) *core.PushDevice {
	return &core.PushDevice{
		ID: r.ID, UserID: r.UserID, SessionIDHash: r.SessionIDHash,
		Endpoint: r.Endpoint, P256dh: r.P256dh, Auth: r.Auth, VAPIDPublicKey: r.VapidPublicKey,
		Label: r.Label, CreatedAt: r.CreatedAt, LastSentAt: r.LastSentAt,
	}
}

// SavePushDevice stores d and returns the stored row; nil when the person has
// limit other devices already. A browser's endpoint is one row: registering it
// again updates it, and moves it to d's person when it was someone else's, as
// a new device of theirs. The person's devices of an earlier server key, which
// no message can reach, are dropped.
func SavePushDevice(ctx context.Context, db orm.Context, d *core.PushDevice, limit int) (*core.PushDevice, error) {
	if d.UserID == "" {
		return nil, errNoPushUser
	}
	if _, err := db.Bun().NewRaw(`DELETE FROM push_subscriptions WHERE user_id = ?0 AND vapid_public_key <> ?1`,
		d.UserID, d.VAPIDPublicKey).Exec(ctx); err != nil {
		return nil, fmt.Errorf("drop push devices of an earlier key: %w", err)
	}
	var rows []*PushSubscription
	err := db.Bun().NewRaw(`
INSERT INTO push_subscriptions AS s
    (id, user_id, session_id_hash, endpoint, p256dh, auth, vapid_public_key, label, created_at)
SELECT ?0, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8
WHERE (SELECT count(*) FROM push_subscriptions WHERE user_id = ?1 AND endpoint <> ?3) < ?9
ON CONFLICT (endpoint) DO UPDATE SET
    id = CASE WHEN s.user_id = EXCLUDED.user_id THEN s.id ELSE EXCLUDED.id END,
    created_at = CASE WHEN s.user_id = EXCLUDED.user_id THEN s.created_at ELSE EXCLUDED.created_at END,
    last_sent_at = CASE WHEN s.user_id = EXCLUDED.user_id THEN s.last_sent_at END,
    last_test_at = CASE WHEN s.user_id = EXCLUDED.user_id THEN s.last_test_at END,
    user_id = EXCLUDED.user_id,
    session_id_hash = EXCLUDED.session_id_hash,
    p256dh = EXCLUDED.p256dh,
    auth = EXCLUDED.auth,
    vapid_public_key = EXCLUDED.vapid_public_key,
    label = EXCLUDED.label
RETURNING id, user_id, session_id_hash, endpoint, p256dh, auth, vapid_public_key, label, created_at, last_sent_at, last_test_at`,
		d.ID, d.UserID, d.SessionIDHash, d.Endpoint, d.P256dh, d.Auth, d.VAPIDPublicKey, d.Label, d.CreatedAt, limit).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("save push device: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return pushDeviceToCore(rows[0]), nil
}

// ListPushDevices is userID's devices that subscribed with vapidPublicKey (the
// others can receive nothing), newest first.
func ListPushDevices(ctx context.Context, db orm.Context, userID, vapidPublicKey string) ([]*core.PushDevice, error) {
	if userID == "" {
		return nil, errNoPushUser
	}
	rows, err := ListPushSubscription(ctx, db,
		orm.WhereEq(PushSubscriptionFieldUserID, userID),
		orm.WhereEq(PushSubscriptionFieldVapidPublicKey, vapidPublicKey),
		orm.WithOrderBy(PushSubscriptionFieldCreatedAt, orm.Desc),
		orm.WithOrderBy(PushSubscriptionFieldID, orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("list push devices: %w", err)
	}
	out := make([]*core.PushDevice, 0, len(rows))
	for _, r := range rows {
		out = append(out, pushDeviceToCore(r))
	}
	return out, nil
}

// RemovePushDevice deletes one of userID's devices. One that is gone, or is
// someone else's, is not an error and deletes nothing.
func RemovePushDevice(ctx context.Context, db orm.Context, userID, id string) error {
	if userID == "" {
		return errNoPushUser
	}
	if _, err := db.Bun().NewDelete().Model((*PushSubscription)(nil)).
		Where("? = ?", bun.Ident(PushSubscriptionFieldUserID), userID).
		Where("? = ?", bun.Ident(PushSubscriptionFieldID), id).
		Exec(ctx); err != nil {
		return fmt.Errorf("remove push device: %w", err)
	}
	return nil
}

// ClaimPushTest is userID's device id, marked as tested at now, or nil when it
// was already tested after since. A device that is not theirs is ok false.
func ClaimPushTest(ctx context.Context, db orm.Context, userID, id string, since, now time.Time) (d *core.PushDevice, ok bool, err error) {
	if userID == "" {
		return nil, false, errNoPushUser
	}
	mine, err := ListPushSubscription(ctx, db, orm.WhereEq(PushSubscriptionFieldUserID, userID), orm.WhereEq(PushSubscriptionFieldID, id))
	if err != nil {
		return nil, false, fmt.Errorf("read push device: %w", err)
	}
	if len(mine) == 0 {
		return nil, false, nil
	}
	res, err := db.Bun().NewUpdate().Model((*PushSubscription)(nil)).
		Set("? = ?", bun.Ident(PushSubscriptionFieldLastTestAt), now).
		Where("? = ?", bun.Ident(PushSubscriptionFieldUserID), userID).
		Where("? = ?", bun.Ident(PushSubscriptionFieldID), id).
		Where("(?0 IS NULL OR ?0 <= ?1)", bun.Ident(PushSubscriptionFieldLastTestAt), since).
		Exec(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("claim push test: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, true, err
	}
	return pushDeviceToCore(mine[0]), true, nil
}

// MarkPushDeviceSent records that a push service accepted a message for the
// device's subscription at now.
func MarkPushDeviceSent(ctx context.Context, db orm.Context, id, endpoint string, now time.Time) error {
	if _, err := db.Bun().NewUpdate().Model((*PushSubscription)(nil)).
		Set("? = ?", bun.Ident(PushSubscriptionFieldLastSentAt), now).
		Where("? = ?", bun.Ident(PushSubscriptionFieldID), id).
		Where("? = ?", bun.Ident(PushSubscriptionFieldEndpoint), endpoint).
		Exec(ctx); err != nil {
		return fmt.Errorf("mark push device sent: %w", err)
	}
	return nil
}

// DropGonePushDevice deletes the device whose subscription the push service
// said has ended. Its keys are matched too: a browser that registered again
// meanwhile, under the same endpoint, keeps its device.
func DropGonePushDevice(ctx context.Context, db orm.Context, d *core.PushDevice) error {
	if _, err := db.Bun().NewDelete().Model((*PushSubscription)(nil)).
		Where("? = ?", bun.Ident(PushSubscriptionFieldID), d.ID).
		Where("? = ?", bun.Ident(PushSubscriptionFieldEndpoint), d.Endpoint).
		Where("? = ?", bun.Ident(PushSubscriptionFieldP256dh), d.P256dh).
		Exec(ctx); err != nil {
		return fmt.Errorf("drop ended push device: %w", err)
	}
	return nil
}
