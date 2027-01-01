# expect: must be an exact https URL
import forge

app = forge.ClientApp {
    name = "mobile"
    platform = "react-native"
    app_id = "com.acme.mobile"
    sign_in = True
    universal_link = "https://links.acme.dev/auth/cb,extra"
}
