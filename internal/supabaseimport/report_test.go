package supabaseimport

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReportListsWhatIsLeftAndNoSecrets(t *testing.T) {
	cat := fixtureCatalog()
	r := &Report{
		Schema: ReportSchema, Mode: ModeWrite,
		Source:    Source{Host: "db.example:5432/postgres", ServerMajor: 17, Schemas: []string{"public"}},
		RowAccess: TranslateRowAccess(cat),
		Users: MapUsers([]AuthUser{
			{ID: "a", Email: strp("a@example.test"), EncryptedPassword: strp(testBcrypt)},
			{ID: "p", Phone: strp("1555")},
		}, nil),
		UsersTotal: 2,
		Buckets:    PlanBuckets([]Bucket{{ID: "Docs", FileSizeLimit: new(int64)}}, nil),
		CronJobs:   SummarizeCronJobs([]CronJob{{Name: "nightly", Schedule: "0 3 * * *", Command: `SELECT net.http_post(url := 'https://example.test', headers := '{"Authorization":"Bearer sentinel-cron-secret"}')`}}),
		Functions:  []Function{{Name: "mailer", UsesSupabase: true}}, FunctionsMode: "keep",
		Changes: []Change{
			{Kind: ChangePolicy, Object: "public.todos"}, {Kind: ChangePolicy, Object: "public.todos"},
			{Kind: ChangeManagedRef, Object: "public.mine", Detail: "CREATE VIEW public.mine AS"},
		},
		ExtensionsLeft: map[string]string{"pg_graphql": "Supabase's", "postgis": "not stock"},
	}
	r.CompileLeft()
	areas := map[string]int{}
	for _, l := range r.Left {
		areas[l.Area]++
	}
	want := map[string]int{"row access": 4, "auth": 1, "storage": 1, "jobs": 1, "functions": 1, "schema": 2}
	for a, n := range want {
		if areas[a] != n {
			t.Errorf("%d %q items left, want %d: %+v", areas[a], a, n, r.Left)
		}
	}
	md := r.Markdown()
	for _, s := range []string{"## Left to do (10)", "`public.todos` ×2", "forge:owner=project_id>owner_id", "pg_cron nightly", "private-docs"} {
		if !strings.Contains(md, s) && !strings.Contains(md, strings.ReplaceAll(s, "private-docs", "docs")) {
			t.Errorf("report lacks %q:\n%s", s, md)
		}
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{md, string(raw)} {
		for _, secret := range []string{testBcrypt, "sentinel-cron-secret", "net.http_post", "Authorization"} {
			if strings.Contains(doc, secret) {
				t.Fatalf("the report carries private content: %s", secret)
			}
		}
		if !strings.Contains(doc, CronCommandsPath) {
			t.Fatal("report lacks private cron artifact path")
		}
	}
}

// The report may promise mode 0600 only where the host has mode bits.
func TestReportSaysHowPrivateFilesAreProtected(t *testing.T) {
	was := hostOS
	t.Cleanup(func() { hostOS = was })
	for goos, want := range map[string]string{
		"linux":   "gitignored, 0600",
		"darwin":  "gitignored, 0600",
		"windows": "gitignored; limited to your account, SYSTEM and Administrators where the drive allows it",
	} {
		hostOS = goos
		r := &Report{
			Files:    []OutputFile{{Path: CronCommandsPath, Private: true, Written: true}},
			CronJobs: []CronJobSummary{{Name: "nightly", Schedule: "0 3 * * *"}},
		}
		r.CompileLeft()
		md := r.Markdown()
		// Once in the list of files, once in what is left to do.
		if n := strings.Count(md, want); n != 2 {
			t.Errorf("%s: the report says %q %d time(s), want 2:\n%s", goos, want, n, md)
		}
		if goos == "windows" && strings.Contains(md, "0600") {
			t.Errorf("the report promises mode 0600 on Windows:\n%s", md)
		}
	}
}
