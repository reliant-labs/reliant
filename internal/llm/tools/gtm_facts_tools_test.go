// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/claimcheck"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/store"
)

// memRegistry is the claims and positioning tables behind the real
// gtm.Service, in memory: what the fact and positioning tools are tested
// over, so the agent's limits are the domain's own.
type memRegistry struct {
	claims    map[string]*store.GtmClaim
	pos       *store.GtmPositioning
	revisions map[int32]*store.GtmPositioningRevision
	// firstParty is the org's first-party sources; nil is none set.
	firstParty *store.GtmFirstPartySource
	// evidence is the server's check of an agent's evidence; nil is none.
	evidence gtm.EvidenceChecker
	now      func() time.Time
	seq      int
}

func newMemRegistry() *memRegistry {
	return &memRegistry{claims: map[string]*store.GtmClaim{}, revisions: map[int32]*store.GtmPositioningRevision{},
		firstParty: &store.GtmFirstPartySource{OrgID: gtmTestOrg, Domains: []string{"acme.dev"}, Repos: []string{"github.com/acme/"}, UpdatedBy: gtmTestUser,
			UpdatedByKind: string(gtm.WrittenByPerson), Revision: 1}}
}

func (m *memRegistry) service() gtm.Service {
	now := m.now
	if now == nil {
		now = gtmNow
	}
	st := &gtm.MockStore{
		InTxFunc: func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
		ListClaimsFunc: func(_ context.Context, f gtm.ClaimFilter) ([]*store.GtmClaim, error) {
			var out []*store.GtmClaim
			for _, c := range m.claims {
				if c.OrgID == f.OrgID && (f.Status == "" || c.Status == string(f.Status)) &&
					(f.Search == "" || strings.Contains(strings.ToLower(c.Text), strings.ToLower(f.Search))) {
					cp := *c
					out = append(out, &cp)
				}
			}
			return out, nil
		},
		GetClaimFunc: func(_ context.Context, org, id string) (*store.GtmClaim, error) {
			c, ok := m.claims[id]
			if !ok || c.OrgID != org {
				return nil, gtm.ErrNotFound
			}
			cp := *c
			return &cp, nil
		},
		CreateClaimFunc: func(_ context.Context, row *store.GtmClaim) error {
			for _, c := range m.claims {
				if c.OrgID == row.OrgID && claimcheck.Normalize(c.Text) == claimcheck.Normalize(row.Text) {
					return gtm.ErrClaimExists
				}
			}
			m.seq++
			row.ID = "fact-" + string(rune('0'+m.seq))
			cp := *row
			m.claims[row.ID] = &cp
			return nil
		},
		UpdateClaimFunc: func(_ context.Context, row *store.GtmClaim, expected int32) error {
			cur, ok := m.claims[row.ID]
			if !ok || cur.Revision != expected {
				return gtm.ErrRevisionConflict
			}
			cp := *row
			cp.Revision = expected + 1
			cp.CreatedByKind = cur.CreatedByKind
			m.claims[row.ID] = &cp
			return nil
		},
		GetPositioningFunc: func(_ context.Context, org string) (*store.GtmPositioning, error) {
			if m.pos == nil || m.pos.OrgID != org {
				return nil, gtm.ErrNotFound
			}
			cp := *m.pos
			return &cp, nil
		},
		CreatePositioningFunc: func(_ context.Context, row *store.GtmPositioning) error {
			if m.pos != nil {
				return gtm.ErrRevisionConflict
			}
			cp := *row
			m.pos = &cp
			return nil
		},
		UpdatePositioningFunc: func(_ context.Context, row *store.GtmPositioning, expected int32) error {
			if m.pos == nil || m.pos.Revision != expected {
				return gtm.ErrRevisionConflict
			}
			cp := *row
			cp.Revision = expected + 1
			m.pos = &cp
			return nil
		},
		CreatePositioningRevisionFunc: func(_ context.Context, row *store.GtmPositioningRevision) error {
			cp := *row
			m.revisions[row.Revision] = &cp
			return nil
		},
		ListPositioningRevisionsFunc: func(_ context.Context, _ string, limit, offset int) ([]*store.GtmPositioningRevision, error) {
			var out []*store.GtmPositioningRevision
			for _, r := range m.revisions {
				cp := *r
				out = append(out, &cp)
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Revision > out[j].Revision })
			out = out[min(offset, len(out)):]
			return out[:min(limit, len(out))], nil
		},
		PrunePositioningRevisionsFunc: func(context.Context, string, int) error { return nil },
		GetFirstPartySourcesFunc: func(context.Context, string) (*store.GtmFirstPartySource, error) {
			if m.firstParty == nil {
				return nil, gtm.ErrNotFound
			}
			cp := *m.firstParty
			return &cp, nil
		},
		CreateFirstPartySourcesFunc: func(_ context.Context, row *store.GtmFirstPartySource) error {
			if m.firstParty != nil {
				return gtm.ErrRevisionConflict
			}
			cp := *row
			m.firstParty = &cp
			return nil
		},
		UpdateFirstPartySourcesFunc: func(_ context.Context, row *store.GtmFirstPartySource, expected int32) error {
			if m.firstParty == nil || m.firstParty.Revision != expected {
				return gtm.ErrRevisionConflict
			}
			cp := *row
			cp.Revision = expected + 1
			m.firstParty = &cp
			return nil
		},
		GetPositioningRevisionFunc: func(_ context.Context, _ string, revision int32) (*store.GtmPositioningRevision, error) {
			r, ok := m.revisions[revision]
			if !ok {
				return nil, gtm.ErrNotFound
			}
			cp := *r
			return &cp, nil
		},
	}
	return gtm.New(gtm.Deps{
		Store: st,
		Gate: &gtm.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, _, org string) (bool, error) {
			return f == featuregate.GTM && org == gtmTestOrg, nil
		}},
		Clock:    &gtm.MockClock{NowFunc: now},
		Evidence: m.evidence,
	})
}

// seed stores a claim as if a person had written it.
func (m *memRegistry) seed(c store.GtmClaim) string {
	m.seq++
	c.ID = "fact-" + string(rune('0'+m.seq))
	c.OrgID = gtmTestOrg
	if c.SourceKind == "" {
		c.SourceKind = string(gtm.ClaimSourceNone)
	}
	c.Revision = 1
	c.CreatedByKind = string(gtm.WrittenByPerson)
	m.claims[c.ID] = &c
	return c.ID
}

const factPermalink = "https://github.com/acme/app/blob/0123456789abcdef0123456789abcdef01234567/internal/sso/saml.go#L10-L20"

func TestSaveGtmFact_Tiers(t *testing.T) {
	m := newMemRegistry()
	tool := newGTMTestTool(ToolSaveGtmFact, m.service(), nil)

	t.Run("an UNVERIFIED fact with a source", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"text":"Up to 10 seats per team","category":"LIMIT","source_url":"https://acme.dev/plans"}`))
		assert.Equal(t, true, out["created"])
		assert.Equal(t, "UNVERIFIED", out["status"])
		assert.Equal(t, "AGENT", out["created_by_kind"], "the badge field round-trips")
		assert.Contains(t, out["note"], "not verified")
	})
	t.Run("a citation stands in for a URL", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"text":"Runs on Linux","category":"CAPABILITY","citation":"README, Requirements"}`))
		assert.Equal(t, "README, Requirements", out["notes"])
	})
	t.Run("no source is refused", func(t *testing.T) {
		resp := runGTM(t, tool, gtmTestChat, `{"text":"Runs on macOS","category":"CAPABILITY"}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "needs its source")
	})
	t.Run("SOURCED with a permalink and an excerpt", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"text":"Supports SAML SSO","category":"CAPABILITY","status":"SOURCED","source_url":"`+factPermalink+`","source_kind":"CODE","excerpt":"func EnableSAML("}`))
		assert.Equal(t, "SOURCED", out["status"])
		assert.Equal(t, "CODE", out["source_kind"])
		assert.Equal(t, "func EnableSAML(", out["excerpt"])
	})
	t.Run("SOURCED evidence is checked by the domain", func(t *testing.T) {
		for name, input := range map[string]string{
			"a branch link":     `{"text":"Supports SCIM","category":"CAPABILITY","status":"SOURCED","source_url":"https://github.com/acme/app/blob/main/scim.go#L1-L9","source_kind":"CODE","excerpt":"SCIM"}`,
			"a missing excerpt": `{"text":"Supports SCIM","category":"CAPABILITY","status":"SOURCED","source_url":"https://docs.acme.dev/scim","source_kind":"DOCS"}`,
			"http docs":         `{"text":"Supports SCIM","category":"CAPABILITY","status":"SOURCED","source_url":"http://docs.acme.dev/scim","source_kind":"DOCS","excerpt":"SCIM"}`,
		} {
			resp := runGTM(t, tool, gtmTestChat, input)
			assert.True(t, resp.IsError, name)
			assert.Contains(t, resp.Content, "Nothing was saved", name)
		}
	})
	t.Run("RETIRED is off the surface, and VERIFIED needs evidence the server checks", func(t *testing.T) {
		for _, st := range []string{"VERIFIED", "RETIRED", "GTM_CLAIM_STATUS_VERIFIED"} {
			resp := runGTM(t, tool, gtmTestChat, `{"text":"Free forever","category":"PRICING","source_url":"https://acme.dev/pricing","status":"`+st+`"}`)
			assert.True(t, resp.IsError, st)
		}
		for _, c := range m.claims {
			assert.NotEqual(t, string(gtm.ClaimVerified), c.Status)
		}
	})
	t.Run("a VERIFIED fact is a person's", func(t *testing.T) {
		id := m.seed(store.GtmClaim{Text: "Hosting costs $5 a month", Category: string(gtm.ClaimPricing), Status: string(gtm.ClaimVerified),
			SourceURL: "https://acme.dev/pricing", SourceKind: string(gtm.ClaimSourcePricingCatalog), VerifiedBy: "u-person"})
		resp := runGTM(t, tool, gtmTestChat, `{"id":"`+id+`","expected_revision":1,"citation":"newer page"}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "Only a person can")
		assert.Equal(t, int32(1), m.claims[id].Revision, "nothing was written")
	})
	t.Run("a person still verifies the agent's fact", func(t *testing.T) {
		var id string
		for k, c := range m.claims {
			if c.Status == string(gtm.ClaimSourced) {
				id = k
			}
		}
		c := m.claims[id]
		got, err := m.service().UpsertClaim(context.Background(), gtm.Actor{Kind: gtm.ActorPerson, UserID: gtmTestUser, OrgID: gtmTestOrg},
			gtm.UpsertClaimInput{ID: id, ExpectedRevision: c.Revision, Status: ptrTo(gtm.ClaimVerified)})
		require.NoError(t, err)
		assert.Equal(t, gtm.ClaimVerified, got.Claim.Status)
		assert.Equal(t, gtm.WrittenByAgent, got.Claim.CreatedByKind)
	})
	t.Run("a duplicate says so clearly", func(t *testing.T) {
		resp := runGTM(t, tool, gtmTestChat, `{"text":"up to 10 seats per team.","category":"LIMIT","source_url":"https://acme.dev/plans"}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "already has this fact")
		assert.Contains(t, resp.Content, "list_gtm_facts")
	})
	t.Run("text and category never change", func(t *testing.T) {
		var id string
		for k := range m.claims {
			id = k
			break
		}
		resp := runGTM(t, tool, gtmTestChat, `{"id":"`+id+`","expected_revision":1,"text":"other"}`)
		assert.True(t, resp.IsError)
	})
}

func ptrTo[T any](v T) *T { return &v }

// With no first-party sources set, nothing is SOURCED, and the refusal says
// how to set them; an UNVERIFIED fact still saves.
func TestSaveGtmFact_NoFirstPartySources(t *testing.T) {
	m := newMemRegistry()
	m.firstParty = nil
	tool := newGTMTestTool(ToolSaveGtmFact, m.service(), nil)
	resp := runGTM(t, tool, gtmTestChat, `{"text":"Supports SAML SSO","category":"CAPABILITY","status":"SOURCED","source_url":"https://docs.acme.dev/sso","source_kind":"DOCS","excerpt":"SAML"}`)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "Set them with save_gtm_first_party_sources")
	assert.Contains(t, resp.Content, "Nothing was saved.")
	out := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"text":"Supports SAML SSO","category":"CAPABILITY","source_url":"https://docs.acme.dev/sso"}`))
	assert.Equal(t, "UNVERIFIED", out["status"])
}

// SOURCED evidence off the org's first-party sources is refused.
func TestSaveGtmFact_FirstPartyEvidence(t *testing.T) {
	m := newMemRegistry()
	tool := newGTMTestTool(ToolSaveGtmFact, m.service(), nil)
	for name, url := range map[string]string{
		"a third-party site":     "https://blog.other.example/acme-sso",
		"an unlisted repo":       "https://github.com/other/app/blob/0123456789abcdef0123456789abcdef01234567/sso.go#L1-L2",
		"userinfo before a host": "https://github.com@evil.example/acme/app",
		"an IP literal":          "https://192.0.2.1/docs",
	} {
		resp := runGTM(t, tool, gtmTestChat, `{"text":"Supports SCIM","category":"CAPABILITY","status":"SOURCED","source_url":"`+url+`","source_kind":"DOCS","excerpt":"SCIM"}`)
		assert.True(t, resp.IsError, name)
		assert.Contains(t, resp.Content, "Invalid source_", name)
	}
}

// An agent edits only the facts an agent added.
func TestSaveGtmFact_PersonsFactIsTheirs(t *testing.T) {
	m := newMemRegistry()
	tool := newGTMTestTool(ToolSaveGtmFact, m.service(), nil)
	id := m.seed(store.GtmClaim{Text: "Up to 10 seats", Category: string(gtm.ClaimLimit), Status: string(gtm.ClaimUnverified), Notes: "the person's note"})
	resp := runGTM(t, tool, gtmTestChat, `{"id":"`+id+`","expected_revision":1,"citation":"Agent: the plans page says 12"}`)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "Only a person can edit a fact a person added")
	assert.Equal(t, "the person's note", m.claims[id].Notes)
}

func TestListGtmFacts(t *testing.T) {
	m := newMemRegistry()
	m.seed(store.GtmClaim{Text: "Hosting costs $5 a month", Category: string(gtm.ClaimPricing), Status: string(gtm.ClaimUnverified), Notes: strings.Repeat("n", 400)})
	out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolListGtmFacts, m.service(), nil), gtmTestChat, `{"search":"hosting"}`))
	facts := out["facts"].([]any)
	require.Len(t, facts, 1)
	f := facts[0].(map[string]any)
	assert.Equal(t, "PRICING", f["category"])
	assert.Equal(t, "UNVERIFIED", f["status"])
	assert.Equal(t, "PERSON", f["created_by_kind"])
	assert.Equal(t, true, f["notes_truncated"])
	assert.Equal(t, float64(1), f["revision"])
	assert.Nil(t, f["source_note"])
}

// A SOURCED fact whose source the org no longer lists says so in the list.
func TestListGtmFacts_RevokedSource(t *testing.T) {
	m := newMemRegistry()
	m.seed(store.GtmClaim{Text: "Hosting costs $5 a month", Category: string(gtm.ClaimPricing), Status: string(gtm.ClaimSourced),
		SourceURL: "https://old.example/pricing", SourceKind: string(gtm.ClaimSourcePricingCatalog), Excerpt: "$5/mo"})
	out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolListGtmFacts, m.service(), nil), gtmTestChat, `{}`))
	f := out["facts"].([]any)[0].(map[string]any)
	assert.Equal(t, "SOURCED", f["status"])
	assert.Contains(t, f["source_note"], "its source is no longer one of your first-party sources")
}

func TestSaveGtmPositioning(t *testing.T) {
	m := newMemRegistry()
	svc := m.service()
	person := gtm.Actor{Kind: gtm.ActorPerson, UserID: gtmTestUser, OrgID: gtmTestOrg}
	_, err := svc.UpdatePositioning(context.Background(), person, gtm.UpdatePositioningInput{
		PositioningMD: "v1", Audiences: []string{"founders"}, BusinessType: gtm.BusinessDeveloperTools, BusinessModels: []gtm.BusinessModel{gtm.ModelFreemium},
	})
	require.NoError(t, err)
	tool := newGTMTestTool(ToolSaveGtmPositioning, svc, nil)

	t.Run("a person's field is changed only with their yes", func(t *testing.T) {
		resp := runGTM(t, tool, gtmTestChat, `{"expected_revision":1,"positioning_md":"Agents that ship."}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "A person wrote positioning_md")
		assert.Contains(t, resp.Content, "confirmed_by_person true")
		assert.Contains(t, resp.Content, "Nothing was saved")
		assert.Equal(t, "v1", m.pos.PositioningMd)
	})
	t.Run("an edit keeps what it does not name, and is the agent's revision", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"expected_revision":1,"positioning_md":"Agents that ship.","confirmed_by_person":true}`))
		assert.Equal(t, "Agents that ship.", out["positioning_md"])
		assert.Equal(t, []any{"founders"}, out["audiences"])
		assert.Equal(t, "DEVELOPER_TOOLS", out["business_type"])
		assert.Equal(t, []any{"FREEMIUM"}, out["business_models"])
		assert.Equal(t, float64(2), out["revision"])
		assert.Equal(t, string(gtm.WrittenByAgent), m.pos.UpdatedByKind)
		require.Contains(t, m.revisions, int32(2), "the history row")
		assert.Equal(t, string(gtm.WrittenByAgent), m.revisions[2].ActorKind)
		assert.Equal(t, "Agents that ship.", m.revisions[2].PositioningMd)
	})
	t.Run("a stale revision is refused, and a person's edit is not overwritten", func(t *testing.T) {
		_, err := svc.UpdatePositioning(context.Background(), person, gtm.UpdatePositioningInput{ExpectedRevision: 2, PositioningMD: "the person's", BusinessType: gtm.BusinessDeveloperTools})
		require.NoError(t, err)
		resp := runGTM(t, tool, gtmTestChat, `{"expected_revision":2,"positioning_md":"stale"}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "revision 3")
		assert.Equal(t, "the person's", m.pos.PositioningMd)
	})
	t.Run("lists replace, an empty business type clears it", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"expected_revision":3,"audiences":["platform teams"],"business_type":"","business_models":["SUBSCRIPTION","USAGE_BASED"],"confirmed_by_person":true}`))
		assert.Equal(t, []any{"platform teams"}, out["audiences"])
		assert.Nil(t, out["business_type"])
		assert.Equal(t, []any{"SUBSCRIPTION", "USAGE_BASED"}, out["business_models"])
		assert.Equal(t, "the person's", out["positioning_md"])
	})
	t.Run("an empty field, and one an agent wrote, need no yes", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"expected_revision":4,"business_type":"B2B_SAAS"}`))
		assert.Equal(t, "B2B_SAAS", out["business_type"])
		out = decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"expected_revision":5,"business_type":"DEVELOPER_TOOLS","audiences":["developers"]}`))
		assert.Equal(t, "DEVELOPER_TOOLS", out["business_type"])
	})
}

// get_gtm_positioning says who last wrote each field, and the latest
// revisions with what each changed.
func TestGetGtmPositioning_Authorship(t *testing.T) {
	m := newMemRegistry()
	svc := m.service()
	person := gtm.Actor{Kind: gtm.ActorPerson, UserID: gtmTestUser, OrgID: gtmTestOrg}
	_, err := svc.UpdatePositioning(context.Background(), person, gtm.UpdatePositioningInput{PositioningMD: "v1", Audiences: []string{"founders"}})
	require.NoError(t, err)
	save := newGTMTestTool(ToolSaveGtmPositioning, svc, nil)
	decodeGTM(t, runGTM(t, save, gtmTestChat, `{"expected_revision":1,"business_type":"B2B_SAAS"}`))
	get := newGTMTestTool(ToolGetGtmPositioning, svc, nil)

	out := decodeGTM(t, runGTM(t, get, gtmTestChat, `{}`))
	assert.Equal(t, float64(2), out["revision"])
	fields := out["fields"].([]any)
	require.Len(t, fields, 4)
	md := fields[0].(map[string]any)
	assert.Equal(t, map[string]any{"field": "positioning_md", "written_by": "PERSON", "user_id": gtmTestUser, "revision": float64(1), "at": md["at"]}, md)
	assert.NotEmpty(t, md["at"])
	assert.Equal(t, "AGENT", fields[2].(map[string]any)["written_by"])
	assert.Equal(t, map[string]any{"field": "business_models", "empty": true}, fields[3])
	recent := out["recent_revisions"].([]any)
	require.Len(t, recent, 2)
	assert.Equal(t, []any{"business_type"}, recent[0].(map[string]any)["changed_fields"])
	assert.Equal(t, "AGENT", recent[0].(map[string]any)["written_by"])
	assert.Nil(t, recent[0].(map[string]any)["positioning_md"], "no text unless asked")
	assert.Contains(t, out["note"], "confirmed_by_person")

	out = decodeGTM(t, runGTM(t, get, gtmTestChat, `{"history":1,"history_text":true}`))
	recent = out["recent_revisions"].([]any)
	require.Len(t, recent, 1)
	assert.Equal(t, "v1", recent[0].(map[string]any)["positioning_md"])
	assert.True(t, runGTM(t, get, gtmTestChat, `{"history":21}`).IsError)

	fp := out["first_party_sources"].(map[string]any)
	assert.Equal(t, []any{"acme.dev"}, fp["domains"])
	assert.Equal(t, []any{"github.com/acme/"}, fp["repos"])
	m.firstParty = nil
	fp = decodeGTM(t, runGTM(t, get, gtmTestChat, `{}`))["first_party_sources"].(map[string]any)
	assert.Equal(t, []any{}, fp["domains"])
	assert.Contains(t, fp["note"], "no fact can be SOURCED")
}

// confirmed_by_person needs a person attending the chat: an unattended run
// is refused before anything is read or written.
func TestSaveGtmPositioning_ConfirmedNeedsAnAttendedChat(t *testing.T) {
	m := newMemRegistry()
	svc := m.service()
	person := gtm.Actor{Kind: gtm.ActorPerson, UserID: gtmTestUser, OrgID: gtmTestOrg}
	_, err := svc.UpdatePositioning(context.Background(), person, gtm.UpdatePositioningInput{PositioningMD: "v1"})
	require.NoError(t, err)
	tool := newGTMTestTool(ToolSaveGtmPositioning, svc, nil)
	input := `{"expected_revision":1,"positioning_md":"agent's","confirmed_by_person":true}`

	unattended := automationpolicy.WithExecution(context.Background(), automationpolicy.Execution{Unattended: true})
	resp, err := tool.Run(rctx.NewToolContext(unattended, gtmTestChat, "thread-1", nil, nil), ToolCall{ID: "call-1", Name: tool.Name(), Input: input})
	require.NoError(t, err)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "nobody is attending this run")
	assert.Equal(t, "v1", m.pos.PositioningMd, "nothing was written")

	out := decodeGTM(t, runGTM(t, tool, gtmTestChat, input))
	assert.Equal(t, "agent's", out["positioning_md"], "an attended chat may confirm")
	assert.True(t, m.revisions[2].ConfirmedByPerson)
}

// confirmed_by_person is the chat's top-level agent's: a sub-agent, a
// workflow node and a thread that cannot be read are refused; the root and a
// fork the person continues may.
func TestSaveGtmPositioning_ConfirmedIsTheTopLevelAgents(t *testing.T) {
	input := `{"expected_revision":1,"positioning_md":"agent's","confirmed_by_person":true}`
	run := func(t *testing.T, thread string) (*memRegistry, ToolResponse) {
		m := newMemRegistry()
		svc := m.service()
		_, err := svc.UpdatePositioning(context.Background(), gtm.Actor{Kind: gtm.ActorPerson, UserID: gtmTestUser, OrgID: gtmTestOrg}, gtm.UpdatePositioningInput{PositioningMD: "v1"})
		require.NoError(t, err)
		tool := newGTMTestTool(ToolSaveGtmPositioning, svc, nil)
		resp, err := tool.Run(rctx.NewToolContext(context.Background(), gtmTestChat, thread, nil, nil), ToolCall{ID: "call-1", Name: tool.Name(), Input: input})
		require.NoError(t, err)
		return m, resp
	}
	for _, thread := range []string{"thread-sub", "thread-node", "thread-missing", ""} {
		t.Run("refused on "+thread, func(t *testing.T) {
			m, resp := run(t, thread)
			assert.True(t, resp.IsError)
			assert.Contains(t, resp.Content, "a sub-agent cannot have heard their yes")
			assert.Equal(t, "v1", m.pos.PositioningMd, "nothing was written")
		})
	}
	for _, thread := range []string{"thread-1", "thread-fork"} {
		t.Run("allowed on "+thread, func(t *testing.T) {
			m, resp := run(t, thread)
			require.False(t, resp.IsError, resp.Content)
			assert.Equal(t, "agent's", m.pos.PositioningMd)
		})
	}
	t.Run("without the flag a sub-agent saves what needs no yes", func(t *testing.T) {
		m := newMemRegistry()
		tool := newGTMTestTool(ToolSaveGtmPositioning, m.service(), nil)
		resp, err := tool.Run(rctx.NewToolContext(context.Background(), gtmTestChat, "thread-sub", nil, nil), ToolCall{ID: "call-1", Name: tool.Name(), Input: `{"expected_revision":0,"positioning_md":"first draft"}`})
		require.NoError(t, err)
		require.False(t, resp.IsError, resp.Content)
	})
}

// list_gtm_facts shows the first-party sources a SOURCED fact must be on.
func TestListGtmFacts_ShowsFirstPartySources(t *testing.T) {
	m := newMemRegistry()
	out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolListGtmFacts, m.service(), nil), gtmTestChat, `{}`))
	fp := out["first_party_sources"].(map[string]any)
	assert.Equal(t, []any{"acme.dev"}, fp["domains"])
	assert.Equal(t, []any{"github.com/acme/"}, fp["repos"])
}

// The tool guidance names the tiers and the evidence rules.
func TestGTMFactTools_Guidance(t *testing.T) {
	d := NewSaveGtmFactTool(gtmChats{}, nil).Description()
	for _, want := range []string{"UNVERIFIED", "SOURCED", "excerpt", "/blob/<40-hex commit sha>/", "#L10-L20", "/blob/main/ is refused",
		"https", "RETIRED is a person's", "evidence the server checks itself", "Never say or imply a fact is verified unless the server verified it",
		"list_gtm_facts", "permalink"} {
		assert.Contains(t, d, want)
	}
	p := NewSaveGtmPositioningTool(gtmChats{}, nil).Description()
	for _, want := range []string{"expected_revision", "conflict", "nothing is overwritten", "restore", "omit keep their current values", "pinned commit",
		"confirmed_by_person", "said yes"} {
		assert.Contains(t, p, want)
	}
	g := NewGetGtmPositioningTool(gtmChats{}, nil).Description()
	for _, want := range []string{"written_by", "recent_revisions", "Draft only empty fields", "refine only fields an agent wrote", "before and after"} {
		assert.Contains(t, g, want)
	}
}

// Every gtm-gated tool runs with no machine, so a no-machine automation that
// names one is never refused, and carries the gtm tag once it is new.
func TestGTMGatedTools_AreServerSafe(t *testing.T) {
	// The registry's gated tools: an integration gated by its manifest's
	// feature (cogny__*) is a server-placed catalog action, not one of them.
	for name, f := range featureGatedTools {
		if f != featuregate.GTM {
			continue
		}
		_, safe := serverSafeTools[name]
		assert.True(t, safe, "%s is gtm-gated but not in serverSafeTools", name)
	}
	for _, name := range []string{ToolSaveGtmPositioning, ToolListGtmFacts, ToolSaveGtmFact, ToolSaveGtmFirstPartySources} {
		assert.Contains(t, registryIndex()[name].Tags, TagGTM, name)
	}
}

// save_gtm_fact verifies a fact on evidence the server checks itself, and
// says so; when the server cannot confirm it, nothing is saved and the
// agent is told why.
func TestSaveGtmFact_Reverification(t *testing.T) {
	for _, refuses := range []bool{false, true} {
		name := "renews stale evidence"
		if refuses {
			name = "refuses changed source"
		}
		t.Run(name, func(t *testing.T) {
			m := newMemRegistry()
			now := gtmNow()
			m.now = func() time.Time { return now }
			calls := 0
			m.evidence = &gtm.MockEvidenceChecker{CheckQuoteFunc: func(_ context.Context, url, excerpt string) (gtm.VerificationMethod, error) {
				calls++
				assert.Equal(t, "https://render.example/pricing", url)
				assert.Equal(t, "The Starter plan costs $7 per month", excerpt)
				if refuses && calls > 1 {
					return "", &gtm.EvidenceError{Reason: "the excerpt is not on that page"}
				}
				return gtm.VerifiedQuoteFound, nil
			}}
			svc := m.service()
			save := newGTMTestTool(ToolSaveGtmFact, svc, nil)
			out := decodeGTM(t, runGTM(t, save, gtmTestChat, `{"text":"Render's Starter plan costs $7 a month","category":"COMPARISON","status":"VERIFIED","source_url":"https://render.example/pricing","source_kind":"PRIMARY_THIRD_PARTY","excerpt":"The Starter plan costs $7 per month"}`))
			id := out["id"].(string)
			before := *m.claims[id]
			now = now.Add(gtm.AgentVerificationRecheck + time.Hour)
			check := newGTMTestTool(ToolCheckGtmClaims, svc, nil)
			const input = `{"text":"Render's Starter plan costs $7 a month."}`
			assert.Equal(t, true, decodeGTM(t, runGTM(t, check, gtmTestChat, input))["blocking"])
			resp := runGTM(t, save, gtmTestChat, `{"id":"`+id+`","expected_revision":1,"status":"VERIFIED"}`)
			require.Equal(t, 2, calls, "status-only re-verification fetches the source again")
			if refuses {
				require.True(t, resp.IsError)
				assert.Contains(t, resp.Content, "the excerpt is not on that page")
				assert.Equal(t, before, *m.claims[id], "failed verification writes nothing")
				return
			}
			require.False(t, resp.IsError, resp.Content)
			assert.Equal(t, now, *m.claims[id].VerifiedAt)
			assert.Equal(t, now.Add(gtm.AgentVerificationRecheck), *m.claims[id].ExpiresOrRecheckAt)
			checked := decodeGTM(t, runGTM(t, check, gtmTestChat, input))
			assert.Equal(t, false, checked["blocking"])
			assert.Equal(t, "MATCHED_VERIFIED", checked["findings"].([]any)[0].(map[string]any)["kind"])
		})
	}
}

func TestSaveGtmFact_AgentVerifies(t *testing.T) {
	const fact = `{"text":"Render's Starter plan costs $7 a month","category":"COMPARISON","status":"VERIFIED","source_url":"https://render.example/pricing","source_kind":"PRIMARY_THIRD_PARTY","excerpt":"The Starter plan costs $7 per month"}`
	t.Run("found", func(t *testing.T) {
		m := newMemRegistry()
		m.evidence = &gtm.MockEvidenceChecker{CheckQuoteFunc: func(_ context.Context, url, excerpt string) (gtm.VerificationMethod, error) {
			assert.Equal(t, "https://render.example/pricing", url)
			assert.Equal(t, "The Starter plan costs $7 per month", excerpt)
			return gtm.VerifiedQuoteFound, nil
		}}
		out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolSaveGtmFact, m.service(), nil), gtmTestChat, fact))
		assert.Equal(t, "VERIFIED", out["status"])
		assert.Equal(t, "AGENT", out["verified_by_kind"])
		assert.Equal(t, "QUOTE_FOUND", out["verification_method"])
		assert.Contains(t, out["note"], "marked as an agent's verification")
		listed := decodeGTM(t, runGTM(t, newGTMTestTool(ToolListGtmFacts, m.service(), nil), gtmTestChat, `{}`))["facts"].([]any)[0].(map[string]any)
		assert.Equal(t, "AGENT", listed["verified_by_kind"])
		checked := decodeGTM(t, runGTM(t, newGTMTestTool(ToolCheckGtmClaims, m.service(), nil), gtmTestChat, `{"text":"Render's Starter plan costs $7 a month."}`))
		assert.Equal(t, false, checked["blocking"])
		finding := checked["findings"].([]any)[0].(map[string]any)
		assert.Equal(t, "MATCHED_VERIFIED", finding["kind"])
		assert.Equal(t, "AGENT", finding["claim_verified_by"])
	})
	t.Run("not found", func(t *testing.T) {
		m := newMemRegistry()
		m.evidence = &gtm.MockEvidenceChecker{CheckQuoteFunc: func(context.Context, string, string) (gtm.VerificationMethod, error) {
			return "", &gtm.EvidenceError{Reason: "the excerpt is not on that page"}
		}}
		resp := runGTM(t, newGTMTestTool(ToolSaveGtmFact, m.service(), nil), gtmTestChat, fact)
		assert.True(t, resp.IsError)
		assert.Equal(t, "the server could not confirm the evidence: the excerpt is not on that page. Nothing was saved.", resp.Content)
		assert.Empty(t, m.claims)
	})
	t.Run("no checker on this server", func(t *testing.T) {
		m := newMemRegistry()
		resp := runGTM(t, newGTMTestTool(ToolSaveGtmFact, m.service(), nil), gtmTestChat, fact)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "a person verifies the fact")
	})
	t.Run("a person's verification is listed as theirs, a legacy one too", func(t *testing.T) {
		m := newMemRegistry()
		m.seed(store.GtmClaim{Text: "Hosting costs $5 a month", Category: string(gtm.ClaimPricing), Status: string(gtm.ClaimVerified),
			SourceURL: "https://acme.dev/pricing", SourceKind: string(gtm.ClaimSourcePricingCatalog), VerifiedBy: "u-person"})
		f := decodeGTM(t, runGTM(t, newGTMTestTool(ToolListGtmFacts, m.service(), nil), gtmTestChat, `{}`))["facts"].([]any)[0].(map[string]any)
		assert.Equal(t, "PERSON", f["verified_by_kind"])
		assert.Equal(t, "PERSON", f["verification_method"])
	})
}

// save_gtm_first_party_sources: an agent sets the org's first-party sources,
// recorded as an agent's in this chat; a list a person set it changes only
// with their yes; and what it set makes its evidence SOURCED.
func TestSaveGtmFirstPartySources(t *testing.T) {
	m := newMemRegistry()
	m.firstParty = nil
	svc := m.service()
	tool := newGTMTestTool(ToolSaveGtmFirstPartySources, svc, nil)

	t.Run("with none set, the agent sets them, recorded as its own", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"expected_revision":0,"domains":["https://Acme.dev/"],"repos":["github.com/acme"]}`))
		fp := out["first_party_sources"].(map[string]any)
		assert.Equal(t, []any{"acme.dev"}, fp["domains"], "normalized by the domain")
		assert.Equal(t, []any{"github.com/acme/"}, fp["repos"])
		assert.Equal(t, "AGENT", fp["written_by"])
		assert.Equal(t, float64(1), out["revision"])
		assert.Equal(t, []any{}, out["previous"].(map[string]any)["domains"], "the lists before, to put back")
		assert.Equal(t, string(gtm.WrittenByAgent), m.firstParty.UpdatedByKind)
		assert.Equal(t, gtmTestChat, m.firstParty.UpdatedChatID)
		assert.Equal(t, gtmTestUser, m.firstParty.UpdatedBy)
	})
	t.Run("a list it omits is kept", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"expected_revision":1,"product_names":["Acme"]}`))
		fp := out["first_party_sources"].(map[string]any)
		assert.Equal(t, []any{"acme.dev"}, fp["domains"])
		assert.Equal(t, []any{"Acme"}, fp["product_names"])
	})
	t.Run("what it set backs a SOURCED fact", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolSaveGtmFact, svc, nil), gtmTestChat,
			`{"text":"Supports SAML SSO","category":"CAPABILITY","status":"SOURCED","source_url":"https://docs.acme.dev/sso","source_kind":"DOCS","excerpt":"SAML"}`))
		assert.Equal(t, "SOURCED", out["status"])
	})
	t.Run("a bad entry and a stale revision are refused", func(t *testing.T) {
		resp := runGTM(t, tool, gtmTestChat, `{"expected_revision":2,"domains":["github.com"]}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "Invalid domains")
		resp = runGTM(t, tool, gtmTestChat, `{"expected_revision":1,"domains":["acme.io"]}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "revision 2")
		assert.Equal(t, []string{"acme.dev"}, m.firstParty.Domains, "nothing was written")
	})
	person := gtm.Actor{Kind: gtm.ActorPerson, UserID: gtmTestUser, OrgID: gtmTestOrg}
	_, err := svc.UpdateFirstPartySources(context.Background(), person, gtm.UpdateFirstPartySourcesInput{ExpectedRevision: 2, Domains: []string{"acme.dev"}, ProductNames: []string{"Acme"}})
	require.NoError(t, err)
	t.Run("a list a person set is changed only with their yes", func(t *testing.T) {
		resp := runGTM(t, tool, gtmTestChat, `{"expected_revision":3,"domains":["acme.io"]}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "A person wrote domains")
		assert.Contains(t, resp.Content, "confirmed_by_person true")
		assert.Equal(t, []string{"acme.dev"}, m.firstParty.Domains)

		out := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"expected_revision":3,"repos":["github.com/acme/"]}`))
		assert.Equal(t, []any{"github.com/acme/"}, out["first_party_sources"].(map[string]any)["repos"], "an empty list a person left needs no yes")

		resp = runGTM(t, tool, gtmTestChat, `{"expected_revision":4,"domains":["acme.io"]}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "A person wrote domains")
		assert.Equal(t, []string{"acme.dev"}, m.firstParty.Domains, "filling repos did not transfer domain ownership")
		unattended := automationpolicy.WithExecution(context.Background(), automationpolicy.Execution{Unattended: true})
		resp, err := tool.Run(rctx.NewToolContext(unattended, gtmTestChat, "thread-1", nil, nil), ToolCall{ID: "call-1", Name: tool.Name(), Input: `{"expected_revision":4,"domains":["acme.io"]}`})
		require.NoError(t, err)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "A person wrote domains")
		assert.Equal(t, []string{"acme.dev"}, m.firstParty.Domains)

		out = decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"expected_revision":4,"domains":["acme.io"],"confirmed_by_person":true}`))
		assert.Equal(t, []any{"acme.io"}, out["first_party_sources"].(map[string]any)["domains"])
		assert.True(t, m.firstParty.ConfirmedByPerson, "the unchanged person-owned domains still needed a yes")
	})
	t.Run("the yes is refused where no person can have said it", func(t *testing.T) {
		_, err := svc.UpdateFirstPartySources(context.Background(), person, gtm.UpdateFirstPartySourcesInput{ExpectedRevision: 5, Domains: []string{"acme.dev"}})
		require.NoError(t, err)
		input := `{"expected_revision":6,"domains":["acme.io"],"confirmed_by_person":true}`
		unattended := automationpolicy.WithExecution(context.Background(), automationpolicy.Execution{Unattended: true})
		resp, err := tool.Run(rctx.NewToolContext(unattended, gtmTestChat, "thread-1", nil, nil), ToolCall{ID: "call-1", Name: tool.Name(), Input: input})
		require.NoError(t, err)
		assert.Contains(t, resp.Content, "nobody is attending this run")
		resp, err = tool.Run(rctx.NewToolContext(context.Background(), gtmTestChat, "thread-sub", nil, nil), ToolCall{ID: "call-1", Name: tool.Name(), Input: input})
		require.NoError(t, err)
		assert.Contains(t, resp.Content, "a sub-agent cannot have heard their yes")
		assert.Equal(t, []string{"acme.dev"}, m.firstParty.Domains, "nothing was written")

		decodeGTM(t, runGTM(t, tool, gtmTestChat, input))
		assert.True(t, m.firstParty.ConfirmedByPerson, "the yes changed a person's list, and is recorded")
	})
	t.Run("guidance", func(t *testing.T) {
		d := tool.Description()
		for _, want := range []string{"expected_revision", "conflict", "confirmed_by_person", "said yes", "owns", "a person sees that"} {
			assert.Contains(t, d, want)
		}
	})
}
