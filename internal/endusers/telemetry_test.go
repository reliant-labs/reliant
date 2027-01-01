// Copyright (c) 2026 Reliant Labs

package endusers_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/endusers"
)

// A failed call's span says which org it was for and never the customer's own
// id for the person, which can be a phone number or a user name.
func TestFailedCallsNeverRecordTheExternalID(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	fail := func(context.Context, string, string) (*core.EndUser, error) { return nil, errors.New("store down") }
	svc := endusers.NewServiceWithForgeMiddleware(&endusers.MockService{ResolveFunc: fail, GetByExternalIDFunc: fail})
	const orgID, externalID = "org-1", "jane-doe-4915550100"
	_, err := svc.Resolve(context.Background(), orgID, externalID)
	require.Error(t, err)
	_, err = svc.GetByExternalID(context.Background(), orgID, externalID)
	require.Error(t, err)

	ended := spans.Ended()
	require.Len(t, ended, 2)
	for _, span := range ended {
		recorded := fmt.Sprint(span.Attributes(), span.Events())
		require.Contains(t, recorded, orgID, "%s records no arguments, so this test proves nothing", span.Name())
		require.NotContains(t, recorded, externalID, span.Name())
	}
}
