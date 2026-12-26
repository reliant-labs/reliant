// Copyright (c) 2026 Reliant Labs
package question

import (
	"context"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/svcerr"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
)

// A chat's reply member answers a node's question as the owner does
// (question_collaboration_test.go has the rules); these are what recording
// the answer first adds to them.

// share turns collaboration on for the fixture's chat: it belongs to qOrg,
// where test-user is its owner and dana holds reply.
func (f *asyncAnswerFixture) share(t *testing.T, gate ReplyGate) {
	t.Helper()
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET org_id = ? WHERE id = ?`, qOrg, f.chatID).Exec(context.Background())
	require.NoError(t, err)
	f.svc.deps.Collaboration = &configv1.ChatCollaborationConfig{Enabled: true}
	f.svc.deps.Replies = gate
}

func (f *asyncAnswerFixture) answerAs(userID, id, responseData string) error {
	_, err := f.svc.ResolveQuestion(qContext(userID), connect.NewRequest(&reliantv1.ResolveQuestionRequest{
		QuestionId: id, Action: "reply", ResponseData: proto.String(responseData),
	}))
	return err
}

// The owner and a reply member answer at once: one of them is recorded, and
// only theirs is sent, under their name.
func TestNodeAnswer_OfTwoPeopleOneWins(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.share(t, qGate{})
	f.askNodeContinue(t, "q-people", "k-people")
	var mu sync.Mutex
	var senders []string
	f.messages.onMain = func(ctx context.Context, _ *reliantv1.SendMessageRequest) error {
		mu.Lock()
		defer mu.Unlock()
		senders = append(senders, auth.MustGetUserID(ctx))
		return nil
	}

	people := []string{"test-user", "dana"}
	answers := []string{fixAnswer, approveAnswer}
	errs := make([]error, len(people))
	var wg sync.WaitGroup
	for i := range people {
		wg.Go(func() { errs[i] = f.answerAs(people[i], "q-people", answers[i]) })
	}
	wg.Wait()

	winner := 0
	if errs[0] != nil {
		winner = 1
	}
	require.NoError(t, errs[winner])
	require.Error(t, errs[1-winner])
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(errs[1-winner]))
	assert.ErrorContains(t, errs[1-winner], "already resolved")
	assert.Equal(t, []string{people[winner]}, senders)

	q := f.status(t, "q-people")
	assert.Equal(t, answers[winner], *q.ResponseData)
	if people[winner] == "test-user" {
		assert.Nil(t, q.AnsweredBy, "NULL means the owner")
	} else {
		require.NotNil(t, q.AnsweredBy)
		assert.Equal(t, "dana", *q.AnsweredBy)
	}
}

// A member's answer whose send failed is sent later as theirs, so the chat
// records them as its author and the send's checks judge them.
func TestNodeAnswer_AMembersOwedAnswerIsSentAsThem(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.share(t, qGate{})
	f.askNodeContinue(t, "q-member", "k-member")
	f.messages.mainErr = svcerr.Unavailable("temporal is away")
	require.NoError(t, f.answerAs("dana", "q-member", fixAnswer))

	var sender string
	f.messages.mainErr = nil
	f.messages.onMain = func(ctx context.Context, _ *reliantv1.SendMessageRequest) error {
		sender = auth.MustGetUserID(ctx)
		return nil
	}
	f.due(t)
	// The reconciler's pass carries no request: membership is the
	// process's, which this context stands in for.
	sent, err := f.svc.DeliverOwedAnswers(authz.WithGrants(authz.WithMembership(context.Background(), memberOf{qOrg: true}), qGrants{}))
	require.NoError(t, err)
	require.Equal(t, 1, sent)
	assert.Equal(t, "dana", sender)

	// The owner's same choice afterwards is not dana's answer sent again.
	err = f.answerAs("test-user", "q-member", fixAnswer)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
}

// A member the funding rule refuses leaves the question pending, for the
// owner to answer.
func TestNodeAnswer_AMemberRefusedByFundingLeavesItPending(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.share(t, qGate{refuse: svcerr.FailedPrecondition("this chat runs on the owner's own AI account")})
	f.askNodeContinue(t, "q-funding", "k-funding")

	err := f.answerAs("dana", "q-funding", fixAnswer)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	assert.Equal(t, db.QuestionStatusPending, f.status(t, "q-funding").Status)
	assert.False(t, f.owed(t, "q-funding"))
	assert.Empty(t, f.messages.mainSends)

	require.NoError(t, f.answerAs("test-user", "q-funding", approveAnswer))
	assert.Equal(t, db.QuestionStatusResolved, f.status(t, "q-funding").Status)
}
