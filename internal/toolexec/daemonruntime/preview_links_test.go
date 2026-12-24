// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

const testPreviewTemplate = "https://{port}-d1.workspaces.example.com"

func previewsChanged(p *previewLinks) bool {
	select {
	case <-p.Changed():
		return true
	default:
		return false
	}
}

// A machine offers links only while a tunnel is open whose gateway named a
// URL. An older gateway names none.
func TestPreviewLinksFollowTheTunnel(t *testing.T) {
	p := newPreviewLinks()
	require.False(t, p.Unreachable(), "a cloud machine needs no tunnel")
	p.needTunnel()
	require.True(t, p.Unreachable())

	older := &tunnelSession{}
	p.opened(older, "")
	require.False(t, p.Open(), "the gateway named no URL")
	require.True(t, p.Unreachable())
	require.False(t, previewsChanged(p))

	p.opened(older, testPreviewTemplate)
	require.True(t, p.Open())
	require.False(t, p.Unreachable())
	require.True(t, previewsChanged(p))

	// A drain: the next session opens before the old one ends.
	newer := &tunnelSession{}
	p.opened(newer, testPreviewTemplate)
	p.ended(older)
	require.True(t, p.Open(), "the older session's end leaves the newer one's links")
	require.False(t, previewsChanged(p))

	p.ended(newer)
	require.False(t, p.Open())
	require.True(t, p.Unreachable())
	require.True(t, previewsChanged(p))
}

// An agent's command gets the template while the tunnel is open, and the
// request's own environment is never written to.
func TestPreviewLinksEnv(t *testing.T) {
	p := newPreviewLinks()
	req := map[string]string{"A": "1"}
	require.Equal(t, req, p.env(req))

	p.opened(&tunnelSession{}, testPreviewTemplate)
	require.Equal(t, map[string]string{"A": "1", daemonpolicy.PreviewURLTemplateEnv: testPreviewTemplate}, p.env(req))
	require.Equal(t, map[string]string{"A": "1"}, req)

	own := map[string]string{daemonpolicy.PreviewURLTemplateEnv: "mine"}
	require.Equal(t, own, p.env(own))
}

// previewURLGateway accepts a tunnel, naming testPreviewTemplate, and holds it
// until the daemon leaves or end is closed.
type previewURLGateway struct {
	reliantv1connect.UnimplementedToolsDaemonServiceHandler
	end chan struct{}
}

func (g previewURLGateway) ConnectPreviewTunnel(ctx context.Context, s *connect.BidiStream[reliantv1.PreviewTunnelFrame, reliantv1.PreviewTunnelFrame]) error {
	if _, err := s.Receive(); err != nil {
		return err
	}
	if err := s.Send(&reliantv1.PreviewTunnelFrame{Frame: &reliantv1.PreviewTunnelFrame_Ack{
		Ack: &reliantv1.PreviewTunnelAck{UrlTemplate: testPreviewTemplate},
	}}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
	case <-g.end:
	}
	return nil
}

// The URL the gateway names in its ack reaches an agent's environment, and
// leaves it when the tunnel ends.
func TestPreviewTunnelAckNamesTheLinks(t *testing.T) {
	gw := previewURLGateway{end: make(chan struct{})}
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewToolsDaemonServiceHandler(gw))
	srv := httptest.NewUnstartedServer(mux)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	links := newPreviewLinks()
	links.needTunnel()
	tunnel := NewPreviewTunnel(PreviewTunnelOptions{
		Client:   NewPreviewTunnelClient(srv.Client(), srv.URL),
		DaemonID: func() string { return "d1" },
		Links:    links,
		// Once ended it stays down for the rest of the test.
		MinDelay: time.Hour,
		MaxDelay: time.Hour,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tunnel.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	testkit.Receive(t, "the tunnel to open", links.Changed())
	require.Equal(t, testPreviewTemplate, links.env(nil)[daemonpolicy.PreviewURLTemplateEnv])
	close(gw.end)
	testkit.Receive(t, "the tunnel to end", links.Changed())
	require.True(t, links.Unreachable())
	require.Empty(t, links.env(nil))
}
