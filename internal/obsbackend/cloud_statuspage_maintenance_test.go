package obsbackend

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var updateStatusWire = flag.Bool("update-status-wire", false,
	"rewrite testdata/statuspage_maintenance/*.request.json from what forge sends (the replies come from the control plane's types)")

// statusWireDir pins the maintenance wire to the control plane's own
// types. Each <rpc>.request.json is what forge sends, which
// control-plane's generated StatusService types (gen/services/status/v1, as
// of control-plane#5698) decoded strictly (protojson, unknown fields
// refused) and protovalidate accepted. Each <rpc>.reply.json is what those
// types encode (protojson.Marshal) for a fully populated reply. A change to
// either side's shape fails here; regenerate both halves from the control
// plane's types, never by hand.
const statusWireDir = "testdata/statuspage_maintenance"

// wireReplayer answers each procedure with its pinned reply and keeps the
// request forge sent.
type wireReplayer struct {
	t    *testing.T
	sent map[string]json.RawMessage
}

func (r *wireReplayer) Call(_ context.Context, procedure string, req, out any) error {
	name := procedure[strings.LastIndex(procedure, "/")+1:]
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if procedure == procDraftStatusUpdate {
		name = "DraftMaintenanceUpdate"
	}
	r.sent[name] = b
	reply, err := os.ReadFile(filepath.Join(statusWireDir, name+".reply.json"))
	if err != nil {
		r.t.Fatal(err)
	}
	return json.Unmarshal(reply, out)
}

func TestStatusMaintenanceWireMatchesTheControlPlane(t *testing.T) {
	r := &wireReplayer{t: t, sent: map[string]json.RawMessage{}}
	c := Cloud{Env: "prod", EnvID: "env-prod", OrgID: "org-1", Caller: r}
	ctx := context.Background()
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	title, silence := "Bigger upgrade", false

	list, err := c.ListStatusMaintenance(ctx, ListStatusMaintenanceRequest{IncludePast: true, PageSize: 200, PageToken: "50"})
	if err != nil {
		t.Fatal(err)
	}
	sched, err := c.ScheduleMaintenance(ctx, ScheduleMaintenanceRequest{
		Title: "Database upgrade", Components: []string{"api", "web"}, StartsAt: at("2026-12-20T02:00:00Z"), EndsAt: at("2026-12-20T04:00:00Z"),
		Body: "The API is read-only during the upgrade.", SilenceAlerts: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	upd, err := c.UpdateMaintenance(ctx, UpdateMaintenanceRequest{
		MaintenanceID: "sm_1", ExpectedRevision: 3, Title: &title, StartsAt: at("2026-12-20T03:00:00Z"), EndsAt: at("2026-12-20T05:00:00Z"),
		Components: []string{"api"}, SilenceAlerts: &silence,
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := c.CancelMaintenance(ctx, CancelMaintenanceRequest{MaintenanceID: "sm_1", ExpectedRevision: 4})
	if err != nil {
		t.Fatal(err)
	}
	drafted, err := c.DraftMaintenanceUpdate(ctx, DraftMaintenanceUpdateRequest{MaintenanceID: "sm_1", ExpectedRevision: 5, Status: "in_progress", Body: "Halfway there."})
	if err != nil {
		t.Fatal(err)
	}

	for name, sent := range r.sent {
		path := filepath.Join(statusWireDir, name+".request.json")
		if *updateStatusWire {
			var v any
			_ = json.Unmarshal(sent, &v)
			b, _ := json.MarshalIndent(v, "", "  ")
			if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		pinned, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got, want any
		_ = json.Unmarshal(sent, &got)
		if err := json.Unmarshal(pinned, &want); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s request drifted from the one the control plane's types accept:\n sent   %s\n pinned %s", name, sent, pinned)
		}
	}
	if len(r.sent) != 5 {
		t.Fatalf("sent %d procedures, want 5: %v", len(r.sent), r.sent)
	}

	// Every field the control plane's reply carries reaches forge's type.
	want := StatusMaintenance{
		ID: "sm_1", EnvID: "env-prod", Title: "Database upgrade", Components: []string{"api", "web"},
		StartsAt: at("2026-12-20T02:00:00Z"), EndsAt: at("2026-12-20T04:00:00Z"), Status: "in_progress",
		PublishedAt: at("2026-12-17T09:05:00Z"), Public: true, Revision: 5, CreatedByKind: "agent",
		CreatedAt: at("2026-12-17T09:00:00Z"), UpdatedAt: at("2026-12-17T09:30:00Z"),
		SilenceAlerts: true, SilenceID: "sil-1", SilenceError: "alert silencing is not configured here",
		Updates: []StatusUpdate{
			{ID: "su_1", Status: "scheduled", Body: "The API is read-only during the upgrade.", State: "published", AuthorKind: "agent",
				AuthorEmail: "ops@example.com", CreatedAt: at("2026-12-17T09:00:00Z"), PublishedAt: at("2026-12-17T09:05:00Z")},
			{ID: "su_2", Status: "in_progress", Body: "Halfway there.", State: "draft", AuthorKind: "agent",
				AuthorEmail: "ops@example.com", CreatedAt: at("2026-12-17T09:30:00Z")},
		},
	}
	if len(list.Maintenance) != 1 || !reflect.DeepEqual(list.Maintenance[0], want) || list.NextPageToken != "1" {
		t.Errorf("list = %+v\nwant %+v", list, want)
	}
	if !reflect.DeepEqual(sched.Maintenance, want) || sched.UpdateID != "su_1" {
		t.Errorf("schedule = %+v", sched)
	}
	if !reflect.DeepEqual(upd.Maintenance, want) || upd.UpdateID != "" {
		t.Errorf("update = %+v", upd)
	}
	wantCancelled := want
	wantCancelled.Status, wantCancelled.CancelledAt = "cancelled", at("2026-12-17T10:00:00Z")
	if !reflect.DeepEqual(cancelled.Maintenance, wantCancelled) {
		t.Errorf("cancel = %+v", cancelled)
	}
	if !reflect.DeepEqual(drafted.Maintenance, want) || drafted.UpdateID != "su_2" {
		t.Errorf("draft = %+v", drafted)
	}
}
