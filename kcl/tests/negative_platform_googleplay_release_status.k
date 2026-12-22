# expect: googleplay.Upload.release_status 'inProgress' is not one of completed, draft
import forge.platforms.googleplay

bad = googleplay.Upload {package_name = "com.acme.app", release_status = "inProgress"}
