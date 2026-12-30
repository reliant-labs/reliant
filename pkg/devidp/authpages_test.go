package devidp

import (
	"os/exec"
	"strconv"
	"testing"
)

func TestConsentAccountSwitch(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required to exercise the consent page")
	}
	script := `
const vm = require("node:vm");
const assert = require("node:assert/strict");
const elements = new Map();
let assigned;
const context = {
 BASE: "", URL, URLSearchParams,
 location: { href: "https://api.example/auth/handoff?req=test%2Frequest", origin: "https://api.example", search: "?req=test%2Frequest", assign: u => assigned = u },
 document: { getElementById: id => { if (!elements.has(id)) elements.set(id, { addEventListener: (event, fn) => elements.get(id)[event] = fn }); return elements.get(id); } },
 fetch: async () => ({ status: 200, json: async () => ({ email: "first@example.com" }) }),
};
vm.createContext(context);
vm.runInContext(SCRIPT, context);
setImmediate(() => {
 assert.equal(typeof elements.get("other").click, "function");
 elements.get("other").click();
 const target = new URL(assigned, context.location.href);
 assert.equal(target.pathname, "/auth/sign-in");
 assert.equal(target.searchParams.get("returnTo"), "/auth/handoff?req=test%2Frequest");
 for (const input of ["", "   ", "https://evil.example/sign-in"]) {
   context.toSignIn(input);
   assert.equal(new URL(assigned, context.location.href).pathname, "/auth/sign-in");
 }
 context.toSignIn("/auth/sign-in?returnTo=provided");
 assert.equal(new URL(assigned).searchParams.get("returnTo"), "provided");
});`
	// Pass the actual rendered page script as data, not a reimplementation.
	cmd := exec.Command(node, "-e", "const SCRIPT = "+strconv.Quote(consentScript)+";\n"+script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("account switching: %v\n%s", err, out)
	}
}
