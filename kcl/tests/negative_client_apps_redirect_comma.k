# expect: must be an absolute path
import forge

app = forge.ClientApp {
    name = "mobile"
    platform = "react-native"
    app_id = "com.acme.mobile"
    sign_in = True
    redirect_path = "/auth/cb,extra"
}
