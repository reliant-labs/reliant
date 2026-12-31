// Copyright (c) 2025 Reliant Labs
package cliconn

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/version"
)

// upgradeRefusal fabricates the server's refusal of an old CLI, as the frozen
// contract shapes it: FailedPrecondition, the reason header, and an ErrorInfo
// detail with the given metadata (none when meta is nil).
func upgradeRefusal(t *testing.T, meta map[string]string, withReason bool) *connect.Error {
	t.Helper()
	ce := connect.NewError(connect.CodeFailedPrecondition,
		errors.New("upgrade required"))
	if meta != nil {
		d, err := connect.NewErrorDetail(&errdetails.ErrorInfo{
			Reason: upgradeRequiredErrorInfoReason, Domain: upgradeRequiredErrorInfoDomain, Metadata: meta,
		})
		if err != nil {
			t.Fatal(err)
		}
		ce.AddDetail(d)
	}
	if withReason {
		ce.Meta().Set(svcerr.ReasonHeader, errreason.UpgradeRequired)
	}
	return ce
}

// exitCode is the status the CLI's main exits with for err, by the method
// forge's cli.ExitCode reads. Importing that package here would link its whole
// command tree into this test.
func exitCode(err error) int {
	var coded interface{ ExitCode() int }
	if errors.As(err, &coded) {
		return coded.ExitCode()
	}
	return 1
}

func TestCLIErrorRendersUpgradeRequired(t *testing.T) {
	full := map[string]string{
		"client_kind": "cli", "client_version": "1.2.0", "min_version": "1.9.0",
		"upgrade_url": "https://reliantlabs.io/download", "upgrade_command": "brew upgrade --cask reliant",
	}
	urlOnly := map[string]string{"client_version": "1.2.0", "min_version": "1.9.0", "upgrade_url": "https://reliantlabs.io/download"}
	// The server's refusal of a request with no Reliant-Client header names
	// no client version or floor.
	unidentified := map[string]string{"upgrade_command": "brew upgrade --cask reliant"}
	local := strings.TrimPrefix(version.Get().Version, "v")

	tests := []struct {
		name     string
		err      error
		want     string
		wantCode int
	}{
		{
			name:     "detail and reason, wrapped by a command",
			err:      fmt.Errorf("listing projects: %w", upgradeRefusal(t, full, true)),
			want:     "reliant 1.2.0 is older than the minimum this server supports (1.9.0). Upgrade: brew upgrade --cask reliant",
			wantCode: upgradeRequiredExitCode,
		},
		{
			name:     "detail without the reason header (a proxy dropped it)",
			err:      upgradeRefusal(t, full, false),
			want:     "reliant 1.2.0 is older than the minimum this server supports (1.9.0). Upgrade: brew upgrade --cask reliant",
			wantCode: upgradeRequiredExitCode,
		},
		{
			name:     "no command falls back to the url",
			err:      upgradeRefusal(t, urlOnly, true),
			want:     "reliant 1.2.0 is older than the minimum this server supports (1.9.0). Upgrade: https://reliantlabs.io/download",
			wantCode: upgradeRequiredExitCode,
		},
		{
			name:     "no floor named: the server refused a request that carried no header",
			err:      upgradeRefusal(t, unidentified, true),
			want:     "this server refused reliant " + local + ": no Reliant-Client version reached it. Upgrade to the latest version: brew upgrade --cask reliant",
			wantCode: upgradeRequiredExitCode,
		},
		{
			name:     "reason header alone, no detail",
			err:      upgradeRefusal(t, nil, true),
			want:     "this server refused reliant " + local + ": no Reliant-Client version reached it. Upgrade to the latest version",
			wantCode: upgradeRequiredExitCode,
		},
		{
			name:     "a floor but no way named",
			err:      upgradeRefusal(t, map[string]string{"client_version": "1.2.0", "min_version": "1.9.0"}, true),
			want:     "reliant 1.2.0 is older than the minimum this server supports (1.9.0). Upgrade: install the latest version",
			wantCode: upgradeRequiredExitCode,
		},
		{
			name:     "another FailedPrecondition is left alone",
			err:      connect.NewError(connect.CodeFailedPrecondition, errors.New("chat not started")),
			want:     "failed_precondition: chat not started",
			wantCode: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CLIError(tt.err)
			if got.Error() != tt.want {
				t.Errorf("rendered:\n  %s\nwant:\n  %s", got, tt.want)
			}
			if code := exitCode(got); code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
		})
	}
}
