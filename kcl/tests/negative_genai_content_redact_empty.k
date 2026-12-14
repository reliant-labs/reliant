"""
Negative test — a GenAIContent.redact pattern is never empty.
"""

# expect: GenAIContent.redact patterns must be non-empty

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        genai_content = forge.GenAIContent {messages = "on", redact = [""]}
    }
})
