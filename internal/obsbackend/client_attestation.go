package obsbackend

// ClientAppAttestation is a forge.ClientApp's attestation as rendered
// (kcl/render.k _render_client_attestation): present only when its mode is
// audit or enforce, with bundle_id and package_name filled from the app id.
type ClientAppAttestation struct {
	// Mode is "audit" or "enforce" (an off declaration renders none).
	Mode    string                       `json:"mode"`
	IOS     *ClientAppAttestationIOS     `json:"ios,omitempty"`
	Android *ClientAppAttestationAndroid `json:"android,omitempty"`
}

// ClientAppAttestationIOS is forge.ClientAppAttestationIOS.
type ClientAppAttestationIOS struct {
	TeamID      string `json:"team_id"`
	BundleID    string `json:"bundle_id"`
	Environment string `json:"environment"`
}

// ClientAppAttestationAndroid is forge.ClientAppAttestationAndroid.
type ClientAppAttestationAndroid struct {
	PackageName        string   `json:"package_name"`
	CloudProjectNumber string   `json:"cloud_project_number"`
	CredentialSecret   string   `json:"credential_secret"`
	CertificateSHA256  []string `json:"certificate_sha256,omitempty"`
	DeviceIntegrity    string   `json:"device_integrity"`
}

// AttestationMode is the app's attestation mode: "off" when it declares none.
func (a ClientApp) AttestationMode() string {
	if a.Attestation == nil || a.Attestation.Mode == "" {
		return "off"
	}
	return a.Attestation.Mode
}
