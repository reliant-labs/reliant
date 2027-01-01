package cli

// A forge.ClientApp's attestation on `forge obs client-key` (forge.ClientApp
// attestation; the control plane's internal/clientattest): sent with the key,
// refused to a control plane that does not verify it, and checked in the echo.

import (
	"context"
	"fmt"
	"io"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

// wireClientAppAttestation is BrowserIngestService's ClientAppAttestation.
type wireClientAppAttestation struct {
	Mode string `json:"mode"`
	Ios  *struct {
		TeamID      string `json:"teamId"`
		BundleID    string `json:"bundleId"`
		Environment string `json:"environment"`
	} `json:"ios,omitempty"`
	Android *struct {
		PackageName        string   `json:"packageName"`
		CloudProjectNumber string   `json:"cloudProjectNumber"`
		CredentialSecret   string   `json:"credentialSecret"`
		CertificateSha256  []string `json:"certificateSha256,omitempty"`
		DeviceIntegrity    string   `json:"deviceIntegrity"`
	} `json:"android,omitempty"`
}

// attestationRequest is the declaration as EnsureKey takes it. A declared app
// with no attestation sends mode off, so removing the declaration switches
// the check off; an app named by flags alone sends nothing (nil), which
// leaves the key's attestation as it is.
func attestationRequest(app obsbackend.ClientApp) map[string]any {
	a := app.Attestation
	if a == nil {
		return map[string]any{"mode": "off"}
	}
	out := map[string]any{"mode": a.Mode}
	if a.IOS != nil {
		out["ios"] = map[string]any{"teamId": a.IOS.TeamID, "bundleId": a.IOS.BundleID, "environment": a.IOS.Environment}
	}
	if a.Android != nil {
		out["android"] = map[string]any{
			"packageName": a.Android.PackageName, "cloudProjectNumber": a.Android.CloudProjectNumber,
			"credentialSecret": a.Android.CredentialSecret, "certificateSha256": a.Android.CertificateSHA256,
			"deviceIntegrity": a.Android.DeviceIntegrity,
		}
	}
	return out
}

// checkAttestationSupported refuses an audit or enforce declaration to a
// control plane that does not advertise verifies-client-attestation, before
// anything is minted.
func checkAttestationSupported(ctx context.Context, c deploytarget.HostedCaller, app obsbackend.ClientApp) error {
	mode := app.AttestationMode()
	if mode == "off" {
		return nil
	}
	reader, err := deploytarget.HostedBundleReader(ctx, c)
	if err != nil {
		return obsbackend.Undetermined("%v", err)
	}
	if err := reader.CheckClientAttestation(app.Name, mode); err != nil {
		return obsbackend.Undetermined("%v", err)
	}
	return nil
}

// checkAttestationEcho refuses an answer that does not hold the declared mode:
// a control plane that dropped the field minted a key that verifies nothing.
func checkAttestationEcho(app obsbackend.ClientApp, echo *wireClientAppAttestation) error {
	mode := app.AttestationMode()
	if mode == "off" {
		return nil
	}
	if echo == nil || echo.Mode != mode {
		return obsbackend.Undetermined("the control plane did not hold %s's attestation (mode %s): its key would admit every batch. It needs a control plane that verifies client attestation", app.Name, mode)
	}
	return nil
}

// obsClientKeyAttestation is the client_key document's attestation: the mode
// and the two routes the app calls.
type obsClientKeyAttestation struct {
	Mode      string `json:"mode"`
	Challenge string `json:"challenge"`
	Session   string `json:"session"`
	Header    string `json:"header"`
}

func clientKeyAttestation(app obsbackend.ClientApp, endpoint string) *obsClientKeyAttestation {
	mode := app.AttestationMode()
	if mode == "off" {
		return nil
	}
	return &obsClientKeyAttestation{Mode: mode, Challenge: endpoint + "/attest/challenge", Session: endpoint + "/attest/session", Header: "X-Reliant-Attestation"}
}

func writeClientKeyAttestation(w io.Writer, a *obsClientKeyAttestation) {
	if a == nil {
		return
	}
	verb := "admitted and labelled forge.client_app.attested"
	if a.Mode == "enforce" {
		verb = "refused (401)"
	}
	fmt.Fprintf(w, "\nAttestation: %s. The app fetches a challenge (POST %s), attests over it, and\n"+
		"exchanges the proof for a session (POST %s) it sends on every batch as %s.\n"+
		"A batch without a valid session is %s.\n", a.Mode, a.Challenge, a.Session, a.Header, verb)
}
