// Copyright (c) 2025 Reliant Labs
package openai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// A run's attribution is a signed assertion for Reliant's gateway alone: a
// direct provider call made under an attributed run's ctx, with the signing
// secret configured, sends no run-attribution header.
func TestDirectProviderCallNeverSendsRunAttribution(t *testing.T) {
	llm.SetRunAttributionSecretForTest(t, "openai-driver-attribution-secret-0123")
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get(auth.RunAttributionHeader))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, chatCompletionBody)
	}))
	t.Cleanup(srv.Close)

	ctx := llm.WithRunAttribution(context.Background(), auth.RunAttributionClaims{OrgID: "org-1", RunID: "run-1"})
	c := NewClient(llm.DriverOptions{Model: models.Model{ID: "gpt-4o", APIModel: "gpt-4o"}, ApiKey: "k", BaseURL: srv.URL, MaxTokens: 100})
	msgs := []message.Message{{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "hi"}}}}
	_, err := c.SendMessages(ctx, nil, msgs, nil)
	require.NoError(t, err)

	require.Len(t, got, 1)
	assert.Empty(t, got[0])
}
