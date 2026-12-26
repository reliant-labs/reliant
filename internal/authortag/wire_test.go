// Copyright (c) 2025 Reliant Labs

package authortag_test

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/authortag"
)

// Wire is what a client is sent of a message's stored author
// (Message.author_user_id / author_name): the member's id and the name they
// had at send time, and never the placeholder the send path records for an
// owner it has no name for.
func TestWire(t *testing.T) {
	s := func(v string) *string { return &v }
	cases := []struct {
		name           string
		userID, author *string
		wantID         string
		wantName       string
	}{
		{name: "nothing recorded (every message before collaboration)", wantID: "", wantName: ""},
		{name: "the owner, named", author: s("Alex"), wantName: "Alex"},
		{name: "the owner, placeholder only", author: s(authortag.FallbackOwnerName)},
		{name: "a member, named", userID: s("u-dana"), author: s("Dana"), wantID: "u-dana", wantName: "Dana"},
		{name: "a member with no recorded name", userID: s("u-dana"), wantID: "u-dana"},
		{name: "a member whose name reads like the placeholder keeps it", userID: s("u-dana"), author: s(authortag.FallbackOwnerName), wantID: "u-dana", wantName: authortag.FallbackOwnerName},
		{name: "blank values are unset", userID: s(" "), author: s("  ")},
		{name: "a name is trimmed", author: s("  Alex "), wantName: "Alex"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, name := authortag.Wire(tc.userID, tc.author)
			if got := deref(id); got != tc.wantID || (tc.wantID == "") != (id == nil) {
				t.Errorf("author_user_id = %q (set %v), want %q", got, id != nil, tc.wantID)
			}
			if got := deref(name); got != tc.wantName || (tc.wantName == "") != (name == nil) {
				t.Errorf("author_name = %q (set %v), want %q", got, name != nil, tc.wantName)
			}
		})
	}
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
