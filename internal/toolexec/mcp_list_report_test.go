package toolexec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/mcp"
)

// A listing leaves out the server that could not list, so the tools alone look
// complete. The report names it.
func TestDaemonMCPRuntime_ListReportNamesTheServerThatFailed(t *testing.T) {
	router := &listingRouter{failing: map[string]bool{"tickets": true}}
	turn := &daemonMCPRuntime{router: router, userID: "user-1", loads: newMCPLoads()}

	listed, report, err := turn.ListProjectToolsReport("/proj")
	require.NoError(t, err)
	assert.Len(t, listed, 1)
	assert.Equal(t, mcp.ListReport{Answered: []string{"docs"}, Failed: []string{"tickets"}}, report)
}

func TestRecordedDaemonID(t *testing.T) {
	laptop := &db.Daemon{ID: "laptop", Name: "laptop"}
	cloud := &db.Daemon{ID: "cloud", Name: "cicd"}
	preferred := &db.Daemon{ID: "cloud", Name: "cicd", IsDefault: true}

	for name, tc := range map[string]struct {
		daemons  []*db.Daemon
		selector *DaemonSelector
		want     string
	}{
		"no machines":                         {want: ""},
		"the only machine":                    {daemons: []*db.Daemon{laptop}, want: "laptop"},
		"the default of several":              {daemons: []*db.Daemon{laptop, preferred}, want: "cloud"},
		"several and no default":              {daemons: []*db.Daemon{laptop, cloud}, want: ""},
		"by name":                             {daemons: []*db.Daemon{laptop, preferred}, selector: &DaemonSelector{Name: "laptop"}, want: "laptop"},
		"a name nobody has":                   {daemons: []*db.Daemon{laptop}, selector: &DaemonSelector{Name: "other"}, want: ""},
		"an id that is not one of the user's": {daemons: []*db.Daemon{laptop}, selector: &DaemonSelector{ID: "stranger"}, want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, RecordedDaemonID(tc.daemons, tc.selector))
		})
	}
}
