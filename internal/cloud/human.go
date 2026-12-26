package cloud

import (
	"errors"

	"github.com/reliant-labs/forge/pkg/credentials"
)

// HumanClientID is a separate storage namespace from delegated forge-cli
// capabilities. Storing an automation token never replaces a human identity.
const HumanClientID = "forge-cli-human"

func lookupCredential(path, endpoint string) (credentials.Credential, error) {
	human, err := credentials.Lookup(path, endpoint, HumanClientID)
	if err == nil {
		if human.Kind != "human" {
			return credentials.Credential{}, errors.New("human credential entry contains a delegated capability; run forge login")
		}
		return human, nil
	}
	if !errors.Is(err, credentials.ErrNotFound) {
		return credentials.Credential{}, err
	}
	return credentials.Lookup(path, endpoint, ClientID)
}

// StoredLogin reports what the credentials file holds for ep, whether or not
// this process would use it: under a host application it does not. path is that
// file; removable is whether `forge logout` removes the entry, which it does
// for a login and not for a token stored with `forge login --token`.
func StoredLogin(ep Endpoint) (path string, found, removable bool, err error) {
	path, err = CredentialsPath()
	if err != nil {
		return "", false, false, err
	}
	stored, err := lookupCredential(path, ep.URL)
	if errors.Is(err, credentials.ErrNotFound) {
		return path, false, false, nil
	}
	if err != nil {
		return path, false, false, err
	}
	return path, true, stored.Kind == KindHuman || stored.Kind == KindOrgLogin, nil
}
