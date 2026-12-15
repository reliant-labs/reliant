# expect: vercel.Project.project_id 'https://acme-web.vercel.app' is not a Vercel project id or name
import forge.platforms.vercel

bad = vercel.Project {org_id = "team_AbC123", project_id = "https://acme-web.vercel.app"}
