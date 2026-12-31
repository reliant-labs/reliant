package v1alpha1

import (
	"fmt"
	"strings"
	"testing"
)

var getPods = []PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}}

// TestClusterRBACOnAnyScheduledKind: clusterRBAC is a Full-only tier any
// scheduled kind may take (workspace-proxy resolves resources cluster-wide).
// It ADDS to the namespaced tier rather than replacing it, so both on one
// workload is valid — including on an operator, whose namespace-local grants
// belong in its Role, not widened into its ClusterRole.
func TestClusterRBACOnAnyScheduledKind(t *testing.T) {
	for _, s := range []WorkloadSpec{
		{Kind: KindService, Image: pinnedImage, ClusterRBAC: getPods},
		{Kind: KindWorker, Image: pinnedImage, ClusterRBAC: getPods},
		{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, ClusterRBAC: getPods},
		{Kind: KindCron, Image: pinnedImage, Args: []string{"x"}, Schedule: "@daily", ClusterRBAC: getPods},
	} {
		mustPass(t, s, ProfileFull)
		mustFail(t, s.Validate(ProfileRestricted), "clusterRBAC: not allowed under the restricted profile")
	}
	mustPass(t, WorkloadSpec{Kind: KindWorker, Image: pinnedImage, ClusterRBAC: getPods, NamespacedRBAC: getPods}, ProfileFull)
	mustPass(t, WorkloadSpec{Kind: KindOperator, Image: pinnedImage, CRDs: []string{"W"}, ClusterRBAC: getPods, NamespacedRBAC: getPods}, ProfileFull)
	gating := WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, Before: []string{"api"}, ClusterRBAC: getPods}
	mustFail(t, gating.Validate(ProfileFull), "clusterRBAC is not allowed on a job with before")
	if !strings.Contains(FullOnlyReason("clusterRBAC"), "Kubernetes API access") {
		t.Errorf("clusterRBAC's Restricted refusal must say why: %q", FullOnlyReason("clusterRBAC"))
	}
}

// TestTerminationGracePeriodOverride (N1): Full-only, 0..3600, pod-bearing
// long-running and batch kinds only.
func TestTerminationGracePeriodOverride(t *testing.T) {
	ok := WorkloadSpec{Kind: KindWorker, Image: pinnedImage, TerminationGracePeriodSeconds: ptr(int32(60))}
	mustPass(t, ok, ProfileFull)
	mustFail(t, ok.Validate(ProfileRestricted), "terminationGracePeriodSeconds: not allowed under the restricted profile")
	mustPass(t, WorkloadSpec{Kind: KindWorker, Image: pinnedImage, TerminationGracePeriodSeconds: ptr(int32(0))}, ProfileFull)
	for _, v := range []int32{-1, 3601} {
		mustFail(t, WorkloadSpec{Kind: KindWorker, Image: pinnedImage, TerminationGracePeriodSeconds: ptr(v)}.Validate(ProfileFull), "terminationGracePeriodSeconds must be 0-3600")
	}
	mustFail(t, WorkloadSpec{Kind: KindTool, Image: pinnedImage, TerminationGracePeriodSeconds: ptr(int32(10))}.Validate(ProfileFull), `terminationGracePeriodSeconds is not supported for kind "tool"`)
	mustFail(t, WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, Before: []string{"api"}, TerminationGracePeriodSeconds: ptr(int32(10))}.Validate(ProfileFull),
		"terminationGracePeriodSeconds is not allowed on a job with before")
}

// TestPreStopSeconds: allowed under every profile (it pauses only the
// author's own pod, bounded), long-running kinds only, 0..MaxPreStopSeconds,
// and an explicit grace period must leave time to drain after the pause.
func TestPreStopSeconds(t *testing.T) {
	ok := WorkloadSpec{Kind: KindService, Image: pinnedImage, PreStopSeconds: ptr(int32(15))}
	mustPass(t, ok, ProfileFull)
	mustPass(t, ok, ProfileRestricted)
	mustPass(t, WorkloadSpec{Kind: KindWorker, Image: pinnedImage, PreStopSeconds: ptr(int32(0))}, ProfileFull)
	mustPass(t, WorkloadSpec{Kind: KindOperator, Image: pinnedImage, Group: "example.com", Version: "v1", CRDs: []string{"Widget"}, PreStopSeconds: ptr(int32(MaxPreStopSeconds))}, ProfileFull)
	for _, v := range []int32{-1, MaxPreStopSeconds + 1} {
		mustFail(t, WorkloadSpec{Kind: KindService, Image: pinnedImage, PreStopSeconds: ptr(v)}.Validate(ProfileFull), "preStopSeconds must be 0-120")
	}
	for _, k := range []WorkloadKind{KindJob, KindCron, KindTool} {
		spec := WorkloadSpec{Kind: k, Image: pinnedImage, Args: []string{"x"}, PreStopSeconds: ptr(int32(5))}
		if k == KindCron {
			spec.Schedule = "@daily"
		}
		mustFail(t, spec.Validate(ProfileFull), fmt.Sprintf("preStopSeconds is not supported for kind %q", k))
	}
	mustPass(t, WorkloadSpec{Kind: KindService, Image: pinnedImage, PreStopSeconds: ptr(int32(15)), TerminationGracePeriodSeconds: ptr(int32(20))}, ProfileFull)
	mustFail(t, WorkloadSpec{Kind: KindService, Image: pinnedImage, PreStopSeconds: ptr(int32(15)), TerminationGracePeriodSeconds: ptr(int32(19))}.Validate(ProfileFull),
		"terminationGracePeriodSeconds (19) must be at least preStopSeconds + 5 (20)")
}

// TestDeploymentStrategy: allowed under every profile (it trades only the
// author's own availability), on the kinds that render a Deployment, and
// never RollingUpdate alongside a ReadWriteOnce volume.
func TestDeploymentStrategy(t *testing.T) {
	for _, k := range []WorkloadKind{KindService, KindWorker, KindOperator} {
		s := WorkloadSpec{Kind: k, Image: pinnedImage, Strategy: StrategyRecreate}
		if k == KindOperator {
			s.CRDs = []string{"W"}
		}
		mustPass(t, s, ProfileFull)
	}
	mustPass(t, WorkloadSpec{Kind: KindWorker, Image: pinnedImage, Strategy: StrategyRecreate}, ProfileRestricted)
	mustFail(t, WorkloadSpec{Kind: KindWorker, Image: pinnedImage, Strategy: "recreate"}.Validate(ProfileFull),
		`strategy "recreate" must be RollingUpdate or Recreate`)
	for _, k := range []WorkloadKind{KindJob, KindCron, KindTool} {
		s := WorkloadSpec{Kind: k, Image: pinnedImage, Args: []string{"x"}, Strategy: StrategyRecreate}
		if k == KindCron {
			s.Schedule = "@daily"
		}
		mustFail(t, s.Validate(ProfileFull), fmt.Sprintf("strategy is not supported for kind %q", k))
	}
	// A ReadWriteOnce volume cannot be mounted by a surge pod, so an
	// explicit RollingUpdate beside storage would deadlock the rollout.
	mustFail(t, WorkloadSpec{Kind: KindService, Image: pinnedImage, StorageGiB: 10, Strategy: StrategyRollingUpdate}.Validate(ProfileFull),
		"strategy RollingUpdate is not allowed with storageGiB")
	mustPass(t, WorkloadSpec{Kind: KindService, Image: pinnedImage, StorageGiB: 10, Strategy: StrategyRecreate}, ProfileFull)
}

// TestPriorityClassName: Full-only, pod-bearing kinds only, a DNS-1123
// subdomain of at most 253 characters.
func TestPriorityClassName(t *testing.T) {
	ok := WorkloadSpec{Kind: KindWorker, Image: pinnedImage, PriorityClassName: "reliant-platform"}
	mustPass(t, ok, ProfileFull)
	mustFail(t, ok.Validate(ProfileRestricted), "priorityClassName: not allowed under the restricted profile")
	for _, v := range []string{"Reliant-Platform", "-leading", "has_underscore", strings.Repeat("a", 254)} {
		mustFail(t, WorkloadSpec{Kind: KindWorker, Image: pinnedImage, PriorityClassName: v}.Validate(ProfileFull),
			"priorityClassName")
	}
	mustFail(t, WorkloadSpec{Kind: KindTool, Image: pinnedImage, PriorityClassName: "reliant-platform"}.Validate(ProfileFull),
		`priorityClassName is not supported for kind "tool"`)
	mustFail(t, WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, Before: []string{"api"}, PriorityClassName: "reliant-platform"}.Validate(ProfileFull),
		"priorityClassName is not allowed on a job with before")
	if !strings.Contains(FullOnlyReason("priorityClassName"), "preempt") {
		t.Errorf("priorityClassName's Restricted refusal must say why: %q", FullOnlyReason("priorityClassName"))
	}
}

// TestActiveDeadlineSeconds (N2): Restricted-allowed, job/cron only, > 0.
func TestActiveDeadlineSeconds(t *testing.T) {
	job := WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, ActiveDeadlineSeconds: ptr(int64(60))}
	mustPass(t, job, ProfileRestricted)
	mustPass(t, WorkloadSpec{Kind: KindCron, Image: pinnedImage, Args: []string{"x"}, Schedule: "@daily", ActiveDeadlineSeconds: ptr(int64(600))}, ProfileFull)
	// A gating job's deadline bounds its initContainer: refused, since an
	// initContainer has no deadline of its own (the Job-level one would be
	// the gated pod's).
	mustFail(t, WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, Before: []string{"api"}, ActiveDeadlineSeconds: ptr(int64(60))}.Validate(ProfileFull),
		"activeDeadlineSeconds is not allowed on a job with before")
	mustFail(t, WorkloadSpec{Kind: KindService, Image: pinnedImage, ActiveDeadlineSeconds: ptr(int64(60))}.Validate(ProfileFull), `activeDeadlineSeconds is not supported for kind "service"`)
	for _, v := range []int64{0, -5} {
		mustFail(t, WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, ActiveDeadlineSeconds: ptr(v)}.Validate(ProfileFull), "activeDeadlineSeconds must be positive")
	}
	if FieldProfiles["activeDeadlineSeconds"] != ProfileRestricted {
		t.Errorf("activeDeadlineSeconds must be Restricted-allowed, got %s", FieldProfiles["activeDeadlineSeconds"])
	}
}

// TestBackoffLimit: Restricted-allowed, standalone jobs only, 0..MaxJobBackoffLimit.
func TestBackoffLimit(t *testing.T) {
	job := func(n int32) WorkloadSpec {
		return WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, BackoffLimit: ptr(n)}
	}
	for _, n := range []int32{0, MaxJobBackoffLimit} {
		mustPass(t, job(n), ProfileRestricted)
	}
	for _, n := range []int32{-1, MaxJobBackoffLimit + 1} {
		mustFail(t, job(n).Validate(ProfileFull), "backoffLimit must be 0-10")
	}
	gating := job(2)
	gating.Before = []string{"api"}
	mustFail(t, gating.Validate(ProfileFull), "backoffLimit is not allowed on a job with before")
	mustFail(t, WorkloadSpec{Kind: KindCron, Image: pinnedImage, Args: []string{"x"}, Schedule: "@daily", BackoffLimit: ptr(int32(2))}.Validate(ProfileFull), `backoffLimit is not supported for kind "cron"`)
	mustFail(t, WorkloadSpec{Kind: KindService, Image: pinnedImage, BackoffLimit: ptr(int32(2))}.Validate(ProfileFull), `backoffLimit is not supported for kind "service"`)
}

// TestPodSecurityOverride (N3): Full-only; only uid/gid/fsGroup/RO rootfs;
// runAsNonRoot stays forced, so uid/gid/fsGroup 0 is refused.
func TestPodSecurityOverride(t *testing.T) {
	ok := WorkloadSpec{Kind: KindService, Image: pinnedImage, SecurityContext: &PodSecurity{
		RunAsUser: ptr(int64(1000)), RunAsGroup: ptr(int64(1000)), FSGroup: ptr(int64(1000)), ReadOnlyRootFilesystem: ptr(false),
	}}
	mustPass(t, ok, ProfileFull)
	mustFail(t, ok.Validate(ProfileRestricted), "securityContext: not allowed under the restricted profile")
	for field, sc := range map[string]*PodSecurity{
		"runAsUser":  {RunAsUser: ptr(int64(0))},
		"runAsGroup": {RunAsGroup: ptr(int64(0))},
		"fsGroup":    {FSGroup: ptr(int64(-1))},
	} {
		mustFail(t, WorkloadSpec{Image: pinnedImage, SecurityContext: sc}.Validate(ProfileFull), "securityContext."+field)
	}
	mustFail(t, WorkloadSpec{Kind: KindTool, Image: pinnedImage, SecurityContext: &PodSecurity{RunAsUser: ptr(int64(1000))}}.Validate(ProfileFull), `securityContext is not supported for kind "tool"`)
	mustFail(t, WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, Before: []string{"api"}, SecurityContext: &PodSecurity{RunAsUser: ptr(int64(1000))}}.Validate(ProfileFull),
		"securityContext is not allowed on a job with before")
}

// TestEnableServiceLinks: Full-only, pod-bearing kinds only, and nothing on a
// gating job (it has no pod of its own).
func TestEnableServiceLinks(t *testing.T) {
	ok := WorkloadSpec{Kind: KindWorker, Image: pinnedImage, EnableServiceLinks: true}
	mustPass(t, ok, ProfileFull)
	mustFail(t, ok.Validate(ProfileRestricted), "enableServiceLinks: not allowed under the restricted profile")
	mustFail(t, WorkloadSpec{Kind: KindTool, Image: pinnedImage, EnableServiceLinks: true}.Validate(ProfileFull), `enableServiceLinks is not supported for kind "tool"`)
	mustFail(t, WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, Before: []string{"api"}, EnableServiceLinks: true}.Validate(ProfileFull),
		"enableServiceLinks is not allowed on a job with before")
	mustPass(t, WorkloadSpec{Kind: KindWorker, Image: pinnedImage}, ProfileRestricted)
}

// TestCronJobHistory: a cron's finished-Job history limits (0-100) and TTL
// (>= 0) are cron-only, and Restricted-allowed. A kind=job is applied by every
// release, so a TTL on it would re-run it on the next apply.
func TestCronJobHistory(t *testing.T) {
	cron := WorkloadSpec{Kind: KindCron, Image: pinnedImage, Args: []string{"x"}, Schedule: "@daily",
		SuccessfulJobsHistoryLimit: ptr(int32(0)), FailedJobsHistoryLimit: ptr(int32(1)), TTLSecondsAfterFinished: ptr(int32(604800))}
	mustPass(t, cron, ProfileFull)
	mustPass(t, cron, ProfileRestricted)
	for _, field := range []string{"successfulJobsHistoryLimit", "failedJobsHistoryLimit", "ttlSecondsAfterFinished"} {
		if FieldProfiles[field] != ProfileRestricted {
			t.Errorf("%s must be Restricted-allowed, got %s", field, FieldProfiles[field])
		}
	}
	mustFail(t, WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, TTLSecondsAfterFinished: ptr(int32(60))}.Validate(ProfileFull),
		`ttlSecondsAfterFinished is not supported for kind "job"`)
	mustFail(t, WorkloadSpec{Kind: KindWorker, Image: pinnedImage, FailedJobsHistoryLimit: ptr(int32(1))}.Validate(ProfileFull),
		`failedJobsHistoryLimit is not supported for kind "worker"`)
	bad := cron
	bad.FailedJobsHistoryLimit = ptr(int32(101))
	mustFail(t, bad.Validate(ProfileFull), "failedJobsHistoryLimit must be 0-100")
	bad = cron
	bad.TTLSecondsAfterFinished = ptr(int32(-1))
	mustFail(t, bad.Validate(ProfileFull), "ttlSecondsAfterFinished must not be negative")
}

// TestCronScheduleFields: concurrencyPolicy (an enum), startingDeadlineSeconds
// (10-86400) and timeZone (an IANA name, never "Local") are cron-only, and
// Restricted-allowed.
func TestCronScheduleFields(t *testing.T) {
	cron := WorkloadSpec{Kind: KindCron, Image: pinnedImage, Args: []string{"x"}, Schedule: "0 3 * * *",
		ConcurrencyPolicy: CronConcurrencyForbid, StartingDeadlineSeconds: ptr(int64(300)), TimeZone: "America/New_York"}
	mustPass(t, cron, ProfileFull)
	for _, field := range []string{"concurrencyPolicy", "startingDeadlineSeconds", "timeZone"} {
		if FieldProfiles[field] != ProfileRestricted {
			t.Errorf("%s must be Restricted-allowed, got %s", field, FieldProfiles[field])
		}
	}
	for _, p := range []CronConcurrencyPolicy{CronConcurrencyAllow, CronConcurrencyForbid, CronConcurrencyReplace} {
		ok := cron
		ok.ConcurrencyPolicy = p
		mustPass(t, ok, ProfileFull)
	}
	for _, tz := range []string{"Etc/UTC", "UTC", "Europe/Berlin", "America/Argentina/Buenos_Aires", "Etc/GMT+5"} {
		ok := cron
		ok.TimeZone = tz
		mustPass(t, ok, ProfileFull)
	}
	for _, d := range []int64{MinCronStartingDeadlineSeconds, MaxCronStartingDeadlineSeconds} {
		ok := cron
		ok.StartingDeadlineSeconds = ptr(d)
		mustPass(t, ok, ProfileFull)
	}

	for _, c := range []struct {
		mutate func(*WorkloadSpec)
		want   string
	}{
		{func(s *WorkloadSpec) { s.ConcurrencyPolicy = "forbid" }, `concurrencyPolicy "forbid" must be Allow, Forbid or Replace`},
		{func(s *WorkloadSpec) { s.StartingDeadlineSeconds = ptr(int64(9)) }, "startingDeadlineSeconds must be 10-86400 (got 9)"},
		{func(s *WorkloadSpec) { s.StartingDeadlineSeconds = ptr(int64(86401)) }, "startingDeadlineSeconds must be 10-86400 (got 86401)"},
		{func(s *WorkloadSpec) { s.TimeZone = "Local" }, `timeZone "Local" is the zone of whatever controller reads it`},
		{func(s *WorkloadSpec) { s.TimeZone = "Mars/Olympus_Mons" }, `timeZone "Mars/Olympus_Mons" is not a known IANA time zone`},
		{func(s *WorkloadSpec) { s.TimeZone = "../etc/passwd" }, `timeZone "../etc/passwd" must be an IANA time zone name`},
		{func(s *WorkloadSpec) { s.TimeZone = "Europe/Berlin " }, `timeZone "Europe/Berlin " must be an IANA time zone name`},
	} {
		bad := cron
		c.mutate(&bad)
		mustFail(t, bad.Validate(ProfileFull), c.want)
	}

	job := WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}}
	for field, mutate := range map[string]func(*WorkloadSpec){
		"concurrencyPolicy":       func(s *WorkloadSpec) { s.ConcurrencyPolicy = CronConcurrencyForbid },
		"startingDeadlineSeconds": func(s *WorkloadSpec) { s.StartingDeadlineSeconds = ptr(int64(60)) },
		"timeZone":                func(s *WorkloadSpec) { s.TimeZone = "Etc/UTC" },
	} {
		bad := job
		mutate(&bad)
		mustFail(t, bad.Validate(ProfileFull), field+` is not supported for kind "job"`)
	}

	// A hosted cron may declare every one of them.
	mustPass(t, cron, ProfileRestricted)
}
