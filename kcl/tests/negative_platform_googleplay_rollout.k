# expect: googleplay.Upload.rollout 1.5 is not a user fraction above 0 and below 1
import forge.platforms.googleplay

bad = googleplay.Upload {package_name = "com.acme.app", track = "production", rollout = 1.5}
