package handlers

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/connections/hostlist"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
)

// SecretRequestFiler files a credential request for a refused step's secret:
// for the run's workflow at the version it ran, the secret the controller
// said it is not listed for, and the host the step sends to
// (secretrequests.Service.FileRefusal). Filing is idempotent, so every
// refused run of the same version finds one request. It decides nothing:
// an owner or admin of the run's organization does, as a person.
type SecretRequestFiler interface {
	FileRefusedSecret(ctx context.Context, runID string, ref stepsecrets.Ref, host string) (requestID string, err error)
}

// secretRequestTimeout bounds filing: the step's refusal never waits long on
// it.
const secretRequestTimeout = 15 * time.Second

// requestRefusedSecret files the request a not-listed refusal can be fixed
// by, and returns the sentence the step's error gains: "" when nothing was
// filed (no filer, another cause, nowhere to pin). The step still fails: an
// unattended run never waits on a person.
func (a *ActionActivity) requestRefusedSecret(ctx context.Context, runID string, err error, host string) string {
	var denied *stepsecrets.DeniedError
	if a.requests == nil || !errors.As(err, &denied) || denied.NotListed == nil || host == "" {
		return ""
	}
	fileCtx, cancel := context.WithTimeout(ctx, secretRequestTimeout)
	defer cancel()
	if _, ferr := a.requests.FileRefusedSecret(fileCtx, runID, *denied.NotListed, host); ferr != nil {
		if activity.IsActivity(ctx) {
			activity.GetLogger(ctx).Warn("[Action] Could not file a request for a refused secret", "runID", runID,
				"secret", denied.NotListed.Name, "error", ferr)
		}
		return ""
	}
	return " A request to use it was sent to the organization's owners and admins (Inbox); run the workflow again once one of them approves it."
}

// stepHost is the host an http/request step sends to, normalized as an
// access entry pins hosts; "" when the step names no literal https URL.
func stepHost(params map[string]any) string {
	raw, _ := params["url"].(string)
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return ""
	}
	if p := u.Port(); p != "" && p != "443" {
		return ""
	}
	hosts, err := hostlist.Normalize([]string{u.Hostname()})
	if err != nil || len(hosts) != 1 {
		return ""
	}
	return hosts[0]
}
