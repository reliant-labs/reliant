"""
Negative test — GenAIContent.sample is in (0, 1].
"""

# expect: GenAIContent.sample must be in (0, 1]

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        genai_content = forge.GenAIContent {messages = "on", sample = 0}
    }
})
