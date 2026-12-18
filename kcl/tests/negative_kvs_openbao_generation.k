# expect: generated OpenBao credentials are not supported
import forge

secret = forge.key_value_store_secret("jobs", "acme-data", forge.OpenBaoStore {})
