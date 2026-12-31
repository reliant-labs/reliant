# expect: googleplay.Upload.rollout needs release_status completed
import forge.platforms.googleplay

bad = googleplay.Upload {package_name = "com.acme.app", track = "production", rollout = 0.2, release_status = "draft"}
