// Copyright (c) 2026 Reliant Labs

package email_test

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/email"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

// gmailWire is a TLS server standing in for the Gmail API: it records the
// raw RFC 2822 message of every messages.send and answers with an id.
type gmailWire struct {
	mu   sync.Mutex
	raws [][]byte
}

func (w *gmailWire) serve(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/messages/send") {
		http.NotFound(rw, r)
		return
	}
	var body struct {
		Raw string `json:"raw"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(body.Raw)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	w.mu.Lock()
	w.raws = append(w.raws, raw)
	w.mu.Unlock()
	rw.Header().Set("Content-Type", "application/json")
	_, _ = rw.Write([]byte(`{"id":"wire-msg-1","threadId":"thr-1","labelIds":["SENT"]}`))
}

func (w *gmailWire) sent() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([][]byte(nil), w.raws...)
}

// wireCatalog is the builtin catalog with gmail's base_url pointed at the
// fake: the shipped manifest and its real go: executor, another host.
type wireCatalog struct {
	manifest *reliantv1.IntegrationManifest
}

func (c wireCatalog) Resolve(uses string) (*catalog.Action, error) {
	a, err := catalog.MustBuiltin().Resolve(uses)
	if err != nil {
		return nil, err
	}
	for _, spec := range c.manifest.GetActions() {
		if spec.GetId() == a.Spec.GetId() {
			return &catalog.Action{Manifest: c.manifest, Spec: spec}, nil
		}
	}
	return a, nil
}

// newWireGmail is the real sender over the real runner, catalog manifest and
// gmail.message_send executor, with only the transport faked.
func newWireGmail(t *testing.T) (email.Service, *gmailWire) {
	t.Helper()
	wire := &gmailWire{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(wire.serve))
	m, err := catalog.MustBuiltin().Manifest("gmail", 1)
	require.NoError(t, err)
	m = proto.Clone(m).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = srv.URL + "/gmail/v1/users/me"
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	g, err := email.NewGmail(email.Deps{
		Runner:      httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool),
		Credentials: &fakeSource{},
		Runs:        ownRuns(),
		Catalog:     wireCatalog{manifest: m},
	})
	require.NoError(t, err)
	return g, wire
}

// decodeSent is a sent message's Subject header and its text/plain and
// text/html parts, decoded as a mail client decodes them. The message must be
// a multipart/alternative, plain text first.
func decodeSent(t *testing.T, raw []byte) (subject, text, html string) {
	t.Helper()
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	require.NoError(t, err)
	subject, err = new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	require.NoError(t, err)
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/alternative", mediaType)
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var types []string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		require.Equal(t, "base64", part.Header.Get("Content-Transfer-Encoding"))
		encoded, err := io.ReadAll(part)
		require.NoError(t, err)
		decoded, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\r", "", "\n", "").Replace(string(encoded)))
		require.NoError(t, err)
		ct, _, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		require.NoError(t, err)
		types = append(types, ct)
		switch ct {
		case "text/plain":
			text = string(decoded)
		case "text/html":
			html = string(decoded)
		}
	}
	require.Equal(t, []string{"text/plain", "text/html"}, types, "plain text first, HTML last")
	return subject, text, html
}

// The approval binds exactly what is sent: through the real Gmail executor
// and MIME builder, the Subject that reaches Gmail decodes to the stored,
// carded and hashed bytes (non-ASCII included), and both body parts decode to
// RenderBody's rendering of the stored markdown, which is what the card
// showed and the hash bound (RenderVersion).
func TestSend_WireContentIsTheApprovedContent(t *testing.T) {
	it := approvedEmail()
	it.EmailSubject = "Lancement de l'été — notre plus grande mise à jour, avec des détails importants pour vous"
	it.BodyMD = "Bonjour,\r\n\r\n  ligne indentée\t\navec espaces finaux   \n\n«café» ☕ — voir la [démo](https://example.com/demo?a=1&b=2).\nfin"
	g, wire := newWireGmail(t)
	f := newFixture(t, it, g)

	card, err := f.approver.Prepare(context.Background(), agent, sendReq, false)
	require.NoError(t, err)
	sent, err := f.approver.Execute(approvedCtx(card.Hash), agent, sendReq, sendRun)
	require.NoError(t, err)
	assert.Equal(t, "wire-msg-1", sent.GmailMessageID)
	assert.Equal(t, gtm.ApprovalHash(it), sent.ApprovalHash, "recorded under the hash of the stored content")

	raws := wire.sent()
	require.Len(t, raws, 1)
	subject, text, html := decodeSent(t, raws[0])
	assert.Equal(t, it.EmailSubject, subject, "subject byte-equal to the approved one")

	want, err := email.RenderBody(it.BodyMD)
	require.NoError(t, err)
	assert.Equal(t, want.Text, text, "the text part is the rendering the card showed")
	assert.Equal(t, want.HTML, html, "the HTML part is the rendering the hash binds")
	assert.Contains(t, html, `<a href="https://example.com/demo?a=1&amp;b=2">démo</a>`, "the link is clickable")
	assert.Contains(t, text, "démo (https://example.com/demo?a=1&b=2)", "and readable as text")
	for _, line := range strings.Split(text, "\n") {
		assert.Contains(t, card.Title, "│ "+line, "the card showed every line of the text part")
	}
}

// A body that is not worth sending is never posted, wherever it is caught.
func TestSend_UnrenderableBodyNeverReachesGmail(t *testing.T) {
	for name, body := range map[string]string{
		"only an image":   "![](https://example.com/logo.png)",
		"nested too deep": strings.Repeat("> ", 200) + "x",
	} {
		t.Run(name, func(t *testing.T) {
			g, wire := newWireGmail(t)
			_, err := g.Send(context.Background(), agent, sendRun, gtm.EmailMessage{To: []string{"ann@example.com"}, Subject: "s", BodyMD: strings.TrimSpace(body)})
			require.ErrorIs(t, err, email.ErrBodyNotRenderable)
			assert.ErrorIs(t, err, gtm.ErrEmailNotSent, "certain nothing left")
			assert.Empty(t, wire.sent())
		})
	}
}

// What the executor would trim never reaches it: an untrimmed row (written
// around the domain's normalization) is refused before anything is sent.
func TestSend_UntrimmedContentNeverReachesGmail(t *testing.T) {
	for name, mutate := range map[string]func(*gtm.Item){
		"subject": func(it *gtm.Item) { it.EmailSubject = "Launch week " },
		"body":    func(it *gtm.Item) { it.BodyMD = "\n" + it.BodyMD + "\n" },
	} {
		t.Run(name, func(t *testing.T) {
			it := approvedEmail()
			mutate(&it)
			g, wire := newWireGmail(t)
			f := newFixture(t, it, g)

			_, err := f.approver.Prepare(context.Background(), agent, sendReq, false)
			require.ErrorIs(t, err, gtm.ErrEmailNotNormalized, "no card")
			_, err = f.approver.Execute(approvedCtx(email.CardHash(it, founder)), agent, sendReq, sendRun)
			require.ErrorIs(t, err, gtm.ErrEmailNotNormalized)

			// The service refuses it too, with no approver in front.
			_, err = f.svc.SendItemEmail(context.Background(), agent, gtm.SendItemEmailInput{
				ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: gtm.ApprovalHash(it), Run: sendRun,
			})
			require.ErrorIs(t, err, gtm.ErrEmailNotNormalized)

			// And the sender itself, called directly.
			_, err = g.Send(context.Background(), agent, sendRun, gtm.EmailMessage{To: it.EmailTo, Subject: it.EmailSubject, BodyMD: it.BodyMD})
			require.ErrorIs(t, err, gtm.ErrEmailNotNormalized)
			assert.ErrorIs(t, err, gtm.ErrEmailNotSent, "certain nothing left")

			assert.Empty(t, wire.sent(), "nothing reached Gmail")
			assert.Empty(t, f.items.snapshot().ApprovalHash, "never held")
		})
	}
}
