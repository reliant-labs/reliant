// Copyright (c) 2025 Reliant Labs

// Package ownmail recognises Reliant's own sign-in and confirmation mails, so
// the mail integrations leave them out of what an agent reads.
//
// A mail is recognised by its sender and its kind, never by what its text
// looks like. Every mail from IdentitySender is withheld. Every other mail
// Reliant sends comes from SenderDomain. The ordinary
// kinds (alerts, billing and security notices) are listed here; any other kind
// from that domain is left out too, so a new ordinary kind is added here.
//
//forge:exclude-contract: a stateless classification table; no state, nothing to mock
package ownmail

import (
	"net/mail"
	"strings"
)

// Notice is what a tool says when it left such a mail out.
const Notice = "Reliant's own sign-in mails aren't shown to agents."

// SearchNotice is what every search says, whether or not it left one out.
const SearchNotice = Notice + " A conversation that couldn't be checked is left out too."

// SenderDomain is the domain Reliant's mail is sent from.
const SenderDomain = "auth.reliantlabs.io"

// IdentitySender is another sender of Reliant's own sign-in mails. The rest of
// its domain sends the sign-in mails of other people's apps, which are read
// like any mail.
const IdentitySender = "reliant-sign-in@mail.reliantidentity.com"

// Query is the Gmail search for the recent mails that may be withheld ones.
const Query = "{from:" + SenderDomain + " from:" + IdentitySender + "} -from:alerts@" + SenderDomain + " newer_than:30d"

// MaxRecent is how many of the mails Query finds, newest first, are looked at.
const MaxRecent = 200

// ordinarySenders send no sign-in or confirmation mail at all.
var ordinarySenders = map[string]bool{
	"alerts@" + SenderDomain: true, // alert notifications
	"hello@" + SenderDomain:  true, // the contact form
}

// confirmPrefixes start the subjects of the confirmation mails. They are
// checked before the ordinary kinds, whose words a name in the subject may hold.
var confirmPrefixes = []string{"confirm ", "approve "}

// ordinaryPrefixes and ordinarySuffixes are the fixed parts of the ordinary
// notices' subjects.
var (
	ordinaryPrefixes = []string{
		"action required: ",
		"restored database ",
		"the minted credential ",
		"observability billing: ",
		"you've reached your ai spend limit in ",
		"you've used 80% of your ai spend limit in ",
		"you've been invited to join ",
		"subscription ended for ",
		"welcome to reliant ",
		"your reliant workspace ",
		"your suspended reliant workspace ",
		"your free sandbox ",
		"your free static sites ",
		"final notice: ",
	}
	ordinarySuffixes = []string{
		" has reached its ai spend limit",
		" has used 80% of its ai spend limit",
		" for you in reliant",
		" no longer has free static hosting",
		" unless you set up billing",
	}
)

// Withheld reports whether the mail with this From and Subject is one of
// Reliant's sign-in or confirmation mails. An empty subject from Reliant's
// domain is withheld: its kind is not known.
func Withheld(from, subject string) bool {
	addr, ours := reliantSender(from)
	if !ours {
		return false
	}
	if addr == IdentitySender {
		return true
	}
	if ordinarySenders[addr] {
		return false
	}
	s := strings.ToLower(strings.Join(strings.Fields(subject), " "))
	for _, p := range confirmPrefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	for _, p := range ordinaryPrefixes {
		if strings.HasPrefix(s, p) {
			return false
		}
	}
	for _, p := range ordinarySuffixes {
		if strings.HasSuffix(s, p) {
			return false
		}
	}
	return true
}

// Mentions reports whether text names one of Reliant's sending addresses.
func Mentions(text string) bool {
	text = strings.ToLower(text)
	return strings.Contains(text, "@"+SenderDomain) || strings.Contains(text, IdentitySender)
}

// reliantSender is the address in from, lower-cased, and whether it is one
// Reliant sends from: IdentitySender, or any at SenderDomain or a subdomain of
// it. A From that does not parse counts as Reliant's when it names one.
func reliantSender(from string) (string, bool) {
	addrs, err := mail.ParseAddressList(from)
	if err != nil || len(addrs) == 0 {
		return "", Mentions(from)
	}
	for _, a := range addrs {
		addr := strings.ToLower(a.Address)
		_, domain, _ := strings.Cut(addr, "@")
		if addr == IdentitySender || domain == SenderDomain || strings.HasSuffix(domain, "."+SenderDomain) {
			return addr, true
		}
	}
	return "", false
}
