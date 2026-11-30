// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
)

func TestGTMOutreachTools_Steps(t *testing.T) {
	steps := []gtm.CampaignStep{
		{ID: "step-1", Position: 1, Title: "Approve", Kind: gtm.StepKindApprove, Status: gtm.StepDoing, Note: "half way", Revision: 2,
			Progress: &gtm.StepProgress{Done: 12, Total: 40, Unit: "approved"}},
		{ID: "step-2", Position: 2, Title: "Draft", Kind: gtm.StepKindDraft, Status: gtm.StepTodo, Revision: 1,
			Progress: &gtm.StepProgress{Done: 3, Unit: "drafted"}},
	}
	mock := func(t *testing.T) *gtm.MockService {
		m := gtmMock(t)
		m.ListCampaignStepsFunc = func(_ context.Context, a gtm.Actor, in gtm.ListCampaignStepsInput) ([]gtm.CampaignStep, error) {
			assert.Equal(t, gtmAgent, a)
			assert.Equal(t, "camp-1", in.CampaignID)
			return steps, nil
		}
		m.UpdateCampaignStepFunc = func(_ context.Context, a gtm.Actor, in gtm.UpdateCampaignStepInput) (gtm.CampaignStep, error) {
			assert.Equal(t, gtmAgent, a)
			s := steps[0]
			if in.Status != nil {
				s.Status = *in.Status
			}
			if in.Note != nil {
				s.Note = *in.Note
			}
			s.Revision++
			return s, nil
		}
		return m
	}

	t.Run("list shows the steps with their counters in short names", func(t *testing.T) {
		m := mock(t)
		out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolListGtmCampaignSteps, m, nil), gtmTestChat, `{"campaign_id":"camp-1"}`))
		got := out["steps"].([]any)
		require.Len(t, got, 2)
		first := got[0].(map[string]any)
		assert.Equal(t, "APPROVE", first["kind"])
		assert.Equal(t, "DOING", first["status"])
		assert.Equal(t, "12/40 approved", first["progress"])
		assert.Equal(t, "3 drafted", got[1].(map[string]any)["progress"])
	})

	t.Run("the agent marks a step DOING or DONE with a note", func(t *testing.T) {
		for _, status := range []string{"DOING", "DONE"} {
			m := mock(t)
			out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolUpdateGtmCampaignStep, m, nil), gtmTestChat,
				`{"id":"step-1","expected_revision":2,"status":"`+status+`","note":"40 of 40 approved"}`))
			in := lastInput[gtm.UpdateCampaignStepInput](t, m, "UpdateCampaignStep")
			assert.Equal(t, "step-1", in.ID)
			assert.Equal(t, int32(2), in.ExpectedRevision)
			require.NotNil(t, in.Status)
			assert.Contains(t, []gtm.CampaignStepStatus{gtm.StepDoing, gtm.StepDone}, *in.Status)
			assert.Equal(t, "40 of 40 approved", *in.Note)
			assert.Nil(t, in.Title)
			assert.Equal(t, float64(3), out["revision"])
		}
	})

	t.Run("anything else is refused before the service is asked", func(t *testing.T) {
		for _, input := range []string{
			`{"id":"step-1","expected_revision":2,"status":"SKIPPED"}`,
			`{"id":"step-1","expected_revision":2,"status":"TODO"}`,
			`{"id":"step-1","expected_revision":2,"status":"done"}`,
			`{"id":"step-1","expected_revision":2}`,
			`{"expected_revision":2,"status":"DONE"}`,
		} {
			m := mock(t)
			resp := runGTM(t, newGTMTestTool(ToolUpdateGtmCampaignStep, m, nil), gtmTestChat, input)
			assert.True(t, resp.IsError, input)
			assert.Zero(t, m.CallCount("UpdateCampaignStep"), input)
		}
	})
}

// Through the real service: an agent's DOING and DONE land, with who and
// when on DONE; another org's step reads as missing.
func TestGTMOutreachTools_UpdateStepRealService(t *testing.T) {
	row := &store.GtmCampaignStep{
		ID: "step-1", OrgID: gtmTestOrg, CampaignID: "camp-1", Position: 1, Title: "Send", Kind: string(gtm.StepKindSend),
		Status: string(gtm.StepTodo), Revision: 1, CreatedBy: "u", UpdatedBy: "u",
	}
	st := &gtm.MockStore{
		InTxFunc: func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
		GetCampaignStepFunc: func(_ context.Context, org, id string) (*store.GtmCampaignStep, error) {
			if org != row.OrgID || id != row.ID {
				return nil, gtm.ErrNotFound
			}
			c := *row
			return &c, nil
		},
		UpdateCampaignStepFunc: func(_ context.Context, r *store.GtmCampaignStep, expected int32) error {
			if r.Revision != row.Revision || expected != row.Revision {
				return gtm.ErrRevisionConflict
			}
			c := *r
			c.Revision = expected + 1
			row = &c
			return nil
		},
		CampaignItemCountsFunc: func(context.Context, string, string) ([]gtm.ItemCount, error) {
			return []gtm.ItemCount{{Format: gtm.FormatColdOutreach, Status: gtm.ItemSent, Count: 2}}, nil
		},
	}
	svc := gtm.New(gtm.Deps{
		Store: st,
		Gate: &gtm.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, _, org string) (bool, error) {
			return f == featuregate.GTM && org == gtmTestOrg, nil
		}},
		Clock: &gtm.MockClock{NowFunc: gtmNow},
	})
	tool := newGTMTestTool(ToolUpdateGtmCampaignStep, svc, nil)

	doing := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"id":"step-1","expected_revision":1,"status":"DOING","note":"sending"}`))
	assert.Equal(t, "DOING", doing["status"])
	assert.Equal(t, "2/2 sent", doing["progress"])
	done := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"id":"step-1","expected_revision":2,"status":"DONE"}`))
	assert.Equal(t, "DONE", done["status"])
	assert.Equal(t, "sending", done["note"])
	assert.Equal(t, gtmTestUser, row.DoneBy)
	require.NotNil(t, row.DoneAt)
	assert.Equal(t, gtmNow(), *row.DoneAt)

	stale := runGTM(t, tool, gtmTestChat, `{"id":"step-1","expected_revision":2,"status":"DOING"}`)
	require.True(t, stale.IsError)
	assert.Contains(t, stale.Content, "changed since you read it")

	other := runGTM(t, tool, gtmOtherChat, `{"id":"step-9","expected_revision":3,"status":"DONE"}`)
	missing := runGTM(t, tool, gtmTestChat, `{"id":"step-9","expected_revision":3,"status":"DONE"}`)
	require.True(t, other.IsError)
	assert.Equal(t, missing.Content, other.Content, "the gate's refusal reads as a missing row")
}

// save_gtm_campaign's direction_md on a live campaign is a person's: the
// service refuses it and the agent is told to propose it in the chat.
func TestGTMTools_SaveCampaignDirectionOnLiveCampaign(t *testing.T) {
	row := &store.GtmCampaign{ID: "camp-1", OrgID: gtmTestOrg, Name: "Launch", Status: string(gtm.CampaignActive), StrategyID: ptr.Of("strat-1"), Revision: 2}
	st := &gtm.MockStore{
		InTxFunc: func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
		GetCampaignFunc: func(_ context.Context, org, id string) (*store.GtmCampaign, error) {
			if org != row.OrgID || id != row.ID {
				return nil, gtm.ErrNotFound
			}
			c := *row
			return &c, nil
		},
	}
	svc := gtm.New(gtm.Deps{
		Store: st,
		Gate: &gtm.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, _, org string) (bool, error) {
			return f == featuregate.GTM && org == gtmTestOrg, nil
		}},
		Clock: &gtm.MockClock{NowFunc: gtmNow},
	})
	resp := runGTM(t, newGTMTestTool(ToolSaveGtmCampaign, svc, nil), gtmTestChat, `{"id":"camp-1","expected_revision":2,"direction_md":"Fintech next."}`)
	require.True(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "Only a person can change the direction of a campaign that is not DRAFT")
	assert.Contains(t, resp.Content, "propose the new direction in the chat")
	assert.Zero(t, st.CallCount("UpdateCampaign"), "nothing was written")
}
