// Copyright (c) 2026 Reliant Labs

package connectionvault_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A failed call's span says which integration or connection it was for and
// never who the person is at the provider: some providers name an account by
// its email address or phone number.
func TestFailedCallsNeverRecordTheProviderAccount(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	down := errors.New("store down")
	svc := connectionvault.NewServiceWithForgeMiddleware(&connectionvault.MockService{
		FindByExternalAccountFunc: func(context.Context, string, string, string) (*core.Connection, error) { return nil, down },
		FindOwnedByExternalAccountFunc: func(context.Context, core.ConnectionOwner, string, string) (*core.Connection, error) {
			return nil, down
		},
		RecordTestResultFunc:      func(context.Context, string, string, string, string) error { return down },
		RecordOwnedTestResultFunc: func(context.Context, core.ConnectionOwner, string, string, string) error { return down },
	})
	ctx := context.Background()
	const known, person = "known-1", "jane-doe-4915550100"
	_, err := svc.FindByExternalAccount(ctx, "user-1", known, person)
	require.ErrorIs(t, err, down)
	_, err = svc.FindOwnedByExternalAccount(ctx, core.ConnectionOwner{}, known, person)
	require.ErrorIs(t, err, down)
	require.ErrorIs(t, svc.RecordTestResult(ctx, "user-1", known, "label", person), down)
	require.ErrorIs(t, svc.RecordOwnedTestResult(ctx, core.ConnectionOwner{}, known, "label", person), down)

	ended := spans.Ended()
	require.Len(t, ended, 4)
	for _, span := range ended {
		recorded := fmt.Sprint(span.Attributes(), span.Events())
		require.Contains(t, recorded, known, "%s records no arguments, so this test proves nothing", span.Name())
		require.NotContains(t, recorded, person, span.Name())
	}
}
