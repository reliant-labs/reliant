# expect: supabase.Functions.project_ref 'https://abc.supabase.co' is not a project ref
import forge.platforms.supabase

bad = supabase.Functions {project_ref = "https://abc.supabase.co"}
