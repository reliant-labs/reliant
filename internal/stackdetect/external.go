package stackdetect

// The deploy tooling each kind of unit usually ships with outside forge: what
// `--kind any` writes into a record-only workload as commented examples.

const (
	supabasePreset   = `supabase.Functions {project_ref = "<ref>"}  # import forge.platforms.supabase; forge skill load deploy/external`
	testflightPreset = `testflight.Upload {apple_id = "<id>", bundle_id = "<bundle id>", ...}  # import forge.platforms.testflight; the build declares its .ipa (forge skill load deploy/external)`

	// supabaseDeployHook is the bare CLI hook for a Supabase unit. --yes
	// because a hook runs with no terminal: Supabase CLI 3 refuses a hosted
	// change it cannot confirm ("Re-run with --yes"), and CLI 2 accepts the
	// flag too.
	supabaseDeployHook = `deploy = ["supabase", "functions", "deploy", "--yes"]`
)

var (
	// dockerHooks: forge builds and pushes the image, and the hook ships the
	// digest.
	dockerHooks = []string{`deploy = ["helm", "upgrade", "--install", "<release>", "./chart", "--set", "image.ref=$FORGE_IMAGE", "--wait"]`}

	externalJS = External{
		Build: "your platform's CLI (vercel deploy --prod, netlify deploy --prod, fly deploy)",
		Hooks: []string{`deploy = ["vercel", "deploy", "--prod"]`},
	}
	externalPython = External{
		Build: "your platform's CLI (fly deploy, gcloud run deploy)",
		Hooks: []string{`deploy = ["fly", "deploy"]`},
	}
	externalRuby = External{
		Build: "your platform's CLI (kamal deploy, fly deploy)",
		Hooks: []string{`deploy = ["kamal", "deploy"]`},
	}
	externalGoRust = External{
		Build: "your platform's CLI (fly deploy, gcloud run deploy)",
		Hooks: []string{`deploy = ["fly", "deploy"]`},
	}
	externalStaticHTML = External{
		Build: "your static host's CLI (netlify deploy --prod, vercel deploy --prod, wrangler pages deploy)",
		Hooks: []string{`deploy = ["netlify", "deploy", "--prod"]`},
	}
	externalFastlane = External{
		Build:  "fastlane beta (an .ipa to TestFlight)",
		Hooks:  []string{`deploy = ["fastlane", "beta"]`},
		Preset: testflightPreset,
	}
)
