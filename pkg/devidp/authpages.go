package devidp

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// Built-in sign-in and consent pages: the two screens a native app's system
// browser shows during a sign-in handoff (RFC 8252), for a project with no
// web frontend to serve them. A project with a frontend keeps its own pages;
// these are minimal on purpose (password sign-in, one Continue button) and
// are mounted only when the project asks (the scaffolded broker's
// builtin_auth_pages).
//
//	GET /auth/sign-in?returnTo=/auth/handoff?req=…   email + password → POST /auth/login → returnTo
//	GET /auth/handoff?req=…                          reads GET /auth/handoff/authorize,
//	                                                 the explicit Continue posts POST /auth/handoff/authorize
//
// The page is static HTML plus a small script that talks to the same JSON
// routes any frontend uses: the credential never leaves the broker's
// HttpOnly cookie, and consent stays an explicit click. Each response sets
// its own Content-Security-Policy (a per-request nonce, same-origin
// connections only), replacing the API's default-deny one that would block
// the script.

// The pages' routes, mounted with mux.Handle(<constant>, http.HandlerFunc(pages.Handle<Name>)).
const (
	SignInPagePath  = "GET /auth/sign-in"
	ConsentPagePath = "GET " + HandoffPagePath
)

// AuthPages serves the built-in pages.
type AuthPages struct {
	appName  string
	basePath string
}

// NewAuthPages builds the pages. appName titles them; appBase is the app's
// public origin plus any base path (the broker's AppBase), of which only the
// path is used: the script calls the routes relative to it.
func NewAuthPages(appName, appBase string) *AuthPages {
	base := ""
	if u, err := url.Parse(appBase); err == nil {
		base = strings.TrimRight(u.Path, "/")
	}
	return &AuthPages{appName: appName, basePath: base}
}

// HandleSignIn serves the sign-in page.
func (p *AuthPages) HandleSignIn(w http.ResponseWriter, _ *http.Request) {
	p.serve(w, "Sign in", signInBody, signInScript)
}

// HandleConsent serves the handoff consent page.
func (p *AuthPages) HandleConsent(w http.ResponseWriter, _ *http.Request) {
	p.serve(w, "Continue to the app", consentBody, consentScript)
}

func (p *AuthPages) serve(w http.ResponseWriter, title, body, script string) {
	nonce, err := pageNonce()
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'nonce-"+nonce+
		"'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	_, _ = fmt.Fprintf(w, pageShell, html.EscapeString(title), nonce, html.EscapeString(p.appName), body,
		nonce, html.EscapeString(p.basePath), script)
}

func pageNonce() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(raw), nil
}

// pageShell takes: title, style nonce, app name, body, script nonce, base path, script.
const pageShell = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>%s</title>
<style nonce="%s">
:root{color-scheme:light dark;font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:Canvas;color:CanvasText}
main{width:min(22rem,calc(100%% - 2rem));padding:1.5rem 0}
h1{font-size:1.25rem;margin:0 0 .25rem}p{margin:.25rem 0 1rem;opacity:.75}
label{display:block;font-size:.875rem;margin:.75rem 0 .25rem}
input{box-sizing:border-box;width:100%%;padding:.6rem .7rem;font:inherit;border:1px solid GrayText;border-radius:.4rem;background:Field;color:FieldText}
button{margin-top:1rem;width:100%%;padding:.7rem;font:inherit;font-weight:600;border:0;border-radius:.4rem;background:AccentColor;color:AccentColorText;cursor:pointer}
button.link{background:none;color:inherit;font-weight:400;text-decoration:underline;margin-top:.5rem;opacity:.75}
button:disabled{opacity:.5;cursor:default}
#msg{min-height:1.25rem;margin-top:.75rem;font-size:.875rem}
#msg.err{color:#b3261e}
</style></head>
<body><main>
<h1>%s</h1>
%s
</main>
<script nonce="%s">
"use strict";
var BASE = "%s";
%s
</script></body></html>`

const signInBody = `<p>Sign in to continue.</p>
<form id="f" autocomplete="on" novalidate>
<label for="email">Email</label><input id="email" name="email" type="email" autocomplete="username" required>
<label for="password">Password</label><input id="password" name="password" type="password" autocomplete="current-password" required>
<label for="totp">Authentication code (only if your account uses one)</label><input id="totp" name="totp" inputmode="numeric" autocomplete="one-time-code">
<button id="go" type="submit">Sign in</button>
</form><div id="msg" role="alert"></div>`

const consentBody = `<p id="who">Checking your sign-in…</p>
<div id="actions" hidden>
<button id="go" type="button">Continue</button>
<button id="other" class="link" type="button">Not you? Use another account</button>
</div><div id="msg" role="alert"></div>`

const pageCommon = `
function $(id){return document.getElementById(id)}
function say(t,err){var m=$("msg");m.textContent=t||"";m.className=err?"err":""}
function json(r){return r.json().catch(function(){return{}})}
`

const signInScript = pageCommon + `
// Only a path inside this app's own consent page is followed: returnTo is
// attacker-supplied input, and anything else would be an open redirect.
function safeReturn(){
  var r=new URLSearchParams(location.search).get("returnTo")||"";
  if(r.indexOf("/auth/handoff")!==0||/[\\\\\s]/.test(r))return "";
  var rest=r.slice("/auth/handoff".length);
  if(rest!==""&&rest[0]!=="?")return "";
  return BASE+r;
}
$("f").addEventListener("submit",function(e){
  e.preventDefault();
  var go=$("go");go.disabled=true;say("");
  fetch(BASE+"/auth/login",{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},
    body:JSON.stringify({email:$("email").value.trim(),password:$("password").value,totp:$("totp").value.trim()})})
  .then(function(r){return json(r).then(function(b){return{ok:r.ok,b:b}})})
  .then(function(x){
    if(!x.ok){say(x.b.error||"Those credentials were not accepted.",true);go.disabled=false;return}
    var to=safeReturn();
    if(to){location.assign(to)}else{say("Signed in. You can return to the app.")}
  })
  .catch(function(){say("Could not reach the server. Try again.",true);go.disabled=false});
});
`

const consentScript = pageCommon + `
var req=new URLSearchParams(location.search).get("req")||"";
function toSignIn(url){
  var u="";
  try{if(url && url.trim()){var t=new URL(url,location.href);if(t.origin===location.origin)u=t.href}}catch(e){}
  location.assign(u||(BASE+"/auth/sign-in?returnTo="+encodeURIComponent("/auth/handoff?req="+encodeURIComponent(req))));
}
if(!req){$("who").textContent="This link is not valid. Start again from the app.";}
else{
  fetch(BASE+"/auth/handoff/authorize?req="+encodeURIComponent(req),{credentials:"same-origin"})
  .then(function(r){return json(r).then(function(b){return{s:r.status,b:b}})})
  .then(function(x){
    if(x.s===401){toSignIn(x.b.sign_in);return}
    if(x.s!==200){$("who").textContent=x.b.error||"This sign-in request is not valid. Start again from the app.";return}
    var a=x.b.account||{};
    var who=a.email||a.name||a.subject||"your account";
    $("who").textContent="Continue as "+who+" to "+(x.b.kind==="native"?"the app on this device":x.b.destination)+"?";
    $("actions").hidden=false;
    $("other").addEventListener("click",function(){toSignIn("")});
    $("go").addEventListener("click",function(){
      var go=$("go");go.disabled=true;say("");
      fetch(BASE+"/auth/handoff/authorize",{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify({req:req})})
      .then(function(r){return json(r).then(function(b){return{s:r.status,b:b}})})
      .then(function(y){
        if(y.s===200&&y.b.redirect){say("Returning to the app…");location.assign(y.b.redirect);return}
        if(y.s===401){toSignIn(y.b.sign_in);return}
        say(y.b.error||"Could not continue. Start again from the app.",true);go.disabled=false;
      })
      .catch(function(){say("Could not reach the server. Try again.",true);go.disabled=false});
    });
  })
  .catch(function(){$("who").textContent="Could not reach the server. Try again."});
}
`
