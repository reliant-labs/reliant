package interceptors

import (
	"testing"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
)

func TestMobileReadAdmission(t *testing.T) {
	expires := time.Now().Add(time.Hour)
	p := &fat.Principal{OrgID: "org", ActingUserID: "user", Scopes: fat.SetOf(fat.ScopeReliantMobileRead), ClientID: fat.ReliantMobileClientID, ExpiresAt: &expires}
	allowed := []string{reliantv1connect.ChatServiceListChatsProcedure, reliantv1connect.ChatServiceGetChatProcedure, reliantv1connect.ChatServiceListMessagesProcedure, reliantv1connect.ProjectServiceListProjectsProcedure, reliantv1connect.StreamingServiceStreamChatUpdatesProcedure}
	want := make(map[string]bool, len(allowed))
	for _, proc := range allowed {
		want[proc] = true
		if err := requireProcedureScope(proc, p); err != nil {
			t.Errorf("%s: %v", proc, err)
		}
	}
	for proc := range procedureScopes {
		if got := requireProcedureScope(proc, p) == nil; got != want[proc] {
			t.Errorf("%s: admitted=%v, want %v", proc, got, want[proc])
		}
	}
	for _, proc := range []string{reliantv1connect.InboxServiceListInboxProcedure, reliantv1connect.ChatServiceGetChatUpdatesProcedure, reliantv1connect.ChatServiceDeleteChatProcedure, "http:/unlisted"} {
		if err := requireProcedureScope(proc, p); err == nil {
			t.Errorf("unexpected admission: %s", proc)
		}
	}
	if err := requireProcedureScope(reliantv1connect.InboxServiceListInboxProcedure, &fat.Principal{Scopes: fat.SetOf(fat.ScopeInboxRead)}); err != nil {
		t.Fatalf("existing inbox grant: %v", err)
	}
	if err := requireProcedureScope(reliantv1connect.ChatServiceGetChatProcedure, &fat.Principal{Scopes: fat.SetOf(fat.ScopeReliantAPI)}); err != nil {
		t.Fatalf("existing api grant: %v", err)
	}
	p.ClientID = "other"
	if err := requireProcedureScope(reliantv1connect.ChatServiceGetChatProcedure, p); err == nil {
		t.Fatal("wrong client admitted")
	}
}
