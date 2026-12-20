# expect: testflight.Upload.apple_id 'com.acme.app' is not an Apple ID
import forge.platforms.testflight

bad = testflight.Upload {apple_id = "com.acme.app", bundle_id = "com.acme.app", short_version = "1.0", api_key = "K", api_issuer = "I"}
