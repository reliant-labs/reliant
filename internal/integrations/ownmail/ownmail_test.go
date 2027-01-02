// Copyright (c) 2025 Reliant Labs

package ownmail

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWithheld(t *testing.T) {
	const noreply = "Reliant <noreply@auth.reliantlabs.io>"
	for name, tc := range map[string]struct {
		from, subject string
		want          bool
	}{
		"a sign-in mail":                         {noreply, "Your sign-in code", true},
		"any kind that is not listed":            {noreply, "Something new", true},
		"no subject":                             {noreply, "", true},
		"another address of the domain":          {"login@auth.reliantlabs.io", "Welcome", true},
		"a subdomain":                            {"login@mail.auth.reliantlabs.io", "Welcome", true},
		"upper case":                             {"NOREPLY@AUTH.RELIANTLABS.IO", "Your sign-in link for Reliant", true},
		"a From that does not parse":             {"Reliant <noreply@auth.reliantlabs.io", "Your sign-in code", true},
		"a confirmation code":                    {noreply, "Confirm a change to prod secrets", true},
		"a change approval code":                 {noreply, "Approve a change to checkout in prod", true},
		"a confirmation with a notice's words":   {noreply, "Confirm deleting the app x has reached its AI spend limit", true},
		"an ordinary notice":                     {noreply, "Action required: 2 new vulnerabilities with a fix in Acme", false},
		"an ordinary notice, folded":             {noreply, "Action required:\r\n an automation of Acme has no AI account to run on", false},
		"a spend notice":                         {noreply, "Acme has used 80% of its AI spend limit", false},
		"the identity's sender":                  {"Reliant <reliant-sign-in@mail.reliantidentity.com>", "Action required: anything", true},
		"the identity's sender, upper case":      {"Reliant-Sign-In@Mail.ReliantIdentity.com", "", true},
		"the identity's sender, unparsable":      {"Reliant <reliant-sign-in@mail.reliantidentity.com", "Hi", true},
		"another app's sign-in mail":             {"Acme <no-reply@mail.reliantidentity.com>", "Your sign-in code", false},
		"an invitation":                          {noreply, "You've been invited to join Acme on Reliant", false},
		"a subscription notice":                  {noreply, "Subscription ended for Acme", false},
		"a new plan":                             {noreply, "Welcome to Reliant Team!", false},
		"a workspace notice":                     {noreply, "Your Reliant workspace is suspended", false},
		"a last notice":                          {noreply, "Final notice: your workspace is deleted tomorrow", false},
		"things that wait":                       {noreply, "7 things wait for you in Reliant", false},
		"a confirmation that waits for you":      {noreply, "Approve a change that waits for you in Reliant", true},
		"an alert":                               {"Reliant Alerts <alerts@auth.reliantlabs.io>", "[FIRING] API is down", false},
		"the contact form":                       {"hello@auth.reliantlabs.io", "Contact form: Ann", false},
		"somebody else":                          {"Ann <ann@example.com>", "Your sign-in code", false},
		"a person at the company":                {"ann@reliantlabs.io", "Your sign-in code", false},
		"a domain that only ends like Reliant's": {"a@notauth.reliantlabs.io", "Your sign-in code", false},
		"the domain in the display name only":    {`"noreply@auth.reliantlabs.io" <ann@example.com>`, "Hi", false},
		"no sender":                              {"", "Your sign-in code", false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, Withheld(tc.from, tc.subject))
		})
	}
}
