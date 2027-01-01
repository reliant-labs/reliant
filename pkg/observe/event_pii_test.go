package observe

import "testing"

func TestLooksLikePIIRecognisesAddresses(t *testing.T) {
	for _, v := range []string{
		"owner@example.test", "first.owner+x@mail.example.test", "sent to owner@example.test.", "<owner@example.test>",
		"o'brien@example.test", "a/b@example.test", "https://example.test/u?email=owner@example.test",
		// Slash is valid in a local part, including at its end. Only actual URL
		// path handles are exempt, never addresses in queries or userinfo.
		"owner/@example.test", "/@example.test", "owner//'@example.test",
		"https://example.test/?email=owner/@example.test", "https://example.test/#owner/@example.test",
		"https://example.test/éééééééé?contact=owner/@example.test",
		"https://example.test/éééééééé#owner/@example.test",
		"https://example.test/éééééééé?tab=1#owner/@example.test",
		"https://example.test?contact=owner/@example.test", "https://example.test#owner/@example.test",
		"https://owner/@example.test@host.test/", "owner/@example.test after https://example.test/@first.last",
		"https://example.test/@first.last owner/@example.test",
		// Several handles in one URL, then an address in it or after it.
		"https://example.test/@first.last/@second.last?to=owner/@example.test", "https://example.test/@first.last/@second.last owner/@example.test",
		// Punctuation right before the @.
		"owner'@example.test", `owner"@example.test`, "owner:@example.test", "owner)@example.test", "owner,;@example.test",
		// A domain that is not ASCII, composed, decomposed and in its encoded form.
		"owner@ex\u00e4mple.test", "owner@exa\u0308mple.test", "\u043f\u043e\u0447\u0442\u0430@\u043f\u0440\u0438\u043c\u0435\u0440.\u0440\u0444", "owner@xn--exmple-cua.test", "owner@example.xn--p1ai",
		// Accepted on purpose, not a fault: a handle with a dot in it, joined by
		// punctuation to the text before it, has the shape of owner'@example.test.
		"via:@first.last", "@a.lee,@b.kim",
	} {
		if !LooksLikePII(v) {
			t.Errorf("LooksLikePII(%q) = false, want true", v)
		}
	}
	for _, v := range []string{
		"@name", "(@name)", "@first.last", "(@first.last)", "by @first.last", "@a.lee, @b.kim", "foo,@scope/package",
		"https://example.test/@name", "https://example.test/@first.last", "https://example.test/@first.last/post-1",
		"http://example.test/u/@first.last", "see https://example.test/@first.last for details",
		"https://example.test/éééééééé/@first.last?tab=1#section",
		"https://example.test/@first.last/@second.last https://example.test/@third.last/@fourth.last",
		"https://example.test/%C3%A9/@first.last", "https://%C3%A9xample.test/@first.last",
		"example.test/a/b?tab=1", "@scope/package", "package@1.2.3", "@scope/package@1.2.3-rc.1", "image@sha256", "a@b", "50% @ checkout",
	} {
		if LooksLikePII(v) {
			t.Errorf("LooksLikePII(%q) = true, want false", v)
		}
	}
}
