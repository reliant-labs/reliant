package interceptors

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
)

type mobileStreamIntrospector struct {
	principal *fat.Principal
	err       error
}

func (s *mobileStreamIntrospector) Introspect(context.Context, string) (*fat.Principal, error) {
	return s.principal, s.err
}

func TestMobileStreamRevalidation(t *testing.T) {
	expiry := time.Now().Add(time.Hour)
	p := &fat.Principal{TokenID: "token", OrgID: "org", ActingUserID: "user", ClientID: fat.ReliantMobileClientID, Scopes: fat.SetOf(fat.ScopeReliantMobileRead), ExpiresAt: &expiry}
	source := &mobileStreamIntrospector{principal: p}
	i, err := NewAuthInterceptor(auth.Settings{Mode: auth.ModeAPIKey, APIKey: "legacy-api-key-secret"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	i.SetAccessTokenIntrospector(source)
	token, err := fat.Mint()
	if err != nil {
		t.Fatal(err)
	}
	check := func() error {
		return i.revalidateMobileStream(context.Background(), reliantv1connect.StreamingServiceStreamChatUpdatesProcedure, token.Plaintext, authn.ChannelAuthorization, p)
	}
	if err := check(); err != nil {
		t.Fatalf("live token: %v", err)
	}
	source.err = auth.ErrAccessTokenInactive
	if err := check(); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("revoked token: %v", err)
	}
	source.err = errors.New("authority down")
	if err := check(); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("unavailable authority: %v", err)
	}
	source.err = nil
	changed := *p
	changed.OrgID = "other"
	source.principal = &changed
	if err := check(); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("changed identity: %v", err)
	}
}

func TestGuardMobileStream(t *testing.T) {
	t.Run("revoked or unavailable", func(t *testing.T) {
		for _, code := range []connect.Code{connect.CodeUnauthenticated, connect.CodeUnavailable} {
			t.Run(code.String(), func(t *testing.T) {
				rejected := connect.NewError(code, errors.New("introspection refused"))
				err := guardMobileStream(context.Background(), time.Now().Add(time.Second), time.Millisecond, func(context.Context) error { return rejected }, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
				if connect.CodeOf(err) != code {
					t.Fatalf("got %v", err)
				}
			})
		}
	})
	t.Run("expiry interrupts stuck revalidation", func(t *testing.T) {
		err := guardMobileStream(context.Background(), time.Now().Add(20*time.Millisecond), time.Millisecond, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
		if connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("handler completion stops watcher", func(t *testing.T) {
		result := errors.New("handler")
		err := guardMobileStream(context.Background(), time.Now().Add(time.Hour), time.Hour, func(context.Context) error { t.Error("unexpected revalidation"); return nil }, func(context.Context) error { return result })
		if !errors.Is(err, result) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("parent cancellation remains cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := guardMobileStream(ctx, time.Now().Add(time.Hour), time.Hour, func(context.Context) error { return nil }, func(ctx context.Context) error { return ctx.Err() })
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	})
}
