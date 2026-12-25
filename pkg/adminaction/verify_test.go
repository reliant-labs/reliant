package adminaction

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/auth"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

func TestVerifierPastClockPreservesReplayRecord(t *testing.T) {
	clock := &testClock{now: time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)}
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{instance: testPod, clock: clock})
	c := a.claimsFor(procRefund, refundBody)
	c.ExpiresAt = clock.Now().Add(MaxTTL)
	tok := a.mint(c)
	a.wantOK(a.post(procRefund, refundBody, tok, nil))
	a.wantRefused(a.post(procRefund, refundBody, tok, nil), http.StatusUnauthorized, RefusalReplay, 1)
}

func TestVerifierUnboundTokenRefusedAcrossDefaultStores(t *testing.T) {
	key := newEnvKey(t, "env-1.1.1")
	clock := newClock()
	podA := newApp(t, key, appOpts{instance: testPod, clock: clock})
	podB := newApp(t, key, appOpts{instance: "api-7f9c-b", clock: clock})
	c := podA.claimsFor(procRefund, refundBody)
	c.Instance = ""
	tok := podA.mint(c)
	podA.wantRefused(podA.post(procRefund, refundBody, tok, nil), http.StatusForbidden, RefusalInstance, 0)
	podB.wantRefused(podB.post(procRefund, refundBody, tok, nil), http.StatusForbidden, RefusalInstance, 0)
}

func TestVerifierUnboundTokenSharedStoreSingleUse(t *testing.T) {
	key := newEnvKey(t, "env-1.1.1")
	clock := newClock()
	store := NewMemoryJTIStore(0) // One store shared by both listeners in this process.
	store.now = clock.Now
	podA := newApp(t, key, appOpts{instance: testPod, clock: clock, jti: store})
	podB := newApp(t, key, appOpts{instance: "api-7f9c-b", clock: clock, jti: store})
	c := podA.claimsFor(procRefund, refundBody)
	c.Instance = ""
	tok := podA.mint(c)
	podA.wantOK(podA.post(procRefund, refundBody, tok, nil))
	podB.wantRefused(podB.post(procRefund, refundBody, tok, nil), http.StatusUnauthorized, RefusalReplay, 0)
}

func TestVerifierWithoutInstanceRequiresExplicitStore(t *testing.T) {
	key := newEnvKey(t, "env-1.1.1")
	a := newApp(t, key, appOpts{})
	for _, bound := range []bool{false, true} {
		for _, explicit := range []bool{false, true} {
			c := a.claimsFor(procRefund, refundBody)
			if !bound {
				c.Instance = ""
			}
			cfg := VerifierConfig{
				Keys:   auth.JWKSSnapshot{Inline: keySet(t, time.Now(), key)},
				Issuer: testIssuer, Audience: AudienceFor(testEnv), Now: a.clock.Now,
			}
			if explicit {
				store := NewMemoryJTIStore(0)
				store.now = a.clock.Now
				cfg.JTI = store
			}
			v, err := NewVerifier(cfg)
			if err != nil {
				t.Fatal(err)
			}
			tok := a.mint(c)
			req := Request{Procedure: procRefund, Body: refundBody}
			_, err = v.Verify(context.Background(), tok, req)
			if explicit {
				if err != nil {
					t.Fatalf("explicit store, bound=%t: %v", bound, err)
				}
				_, err = v.Verify(context.Background(), tok, req)
				if reason, _ := svcerr.ReasonOf(err); reason != RefusalReplay {
					t.Fatalf("explicit store replay, bound=%t: %v", bound, err)
				}
			} else if reason, _ := svcerr.ReasonOf(err); reason != RefusalInstance {
				t.Fatalf("default store without instance, bound=%t: %v", bound, err)
			}
		}
	}
}
