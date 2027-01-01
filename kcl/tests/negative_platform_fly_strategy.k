# expect: fly.App.strategy 'fast' is not one of rolling, immediate, canary, bluegreen
import forge.platforms.fly

bad = fly.App {app = "acme-api", strategy = "fast"}
