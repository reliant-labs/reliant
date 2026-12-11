# GENERATED from pkg/observe/genai/conventions. DO NOT EDIT.
# Regenerate: go test ./pkg/observe/genai/conventions -run TestKCLContent -update
#
# The attribute keys that carry GenAI content (prompts, completions, tool
# arguments and results) in every convention forge reads, as anchored RE2
# patterns. A literal dot is [.], so no pattern holds a backslash or quote:
# each embeds as is in KCL, YAML and an OTTL string literal.
#
# GENAI_CONTENT_MESSAGES_KEY_PATTERNS and GENAI_CONTENT_TOOL_IO_KEY_PATTERNS
# are the two switches' keys (forge.Observability.genai_content.messages and
# .tool_io). On a tool span (gen_ai.operation.name == "execute_tool") EVERY
# content key is tool I/O (conventions.ContentCategory).
#
# GENAI_CONTENT_STRIP_STATEMENTS deletes every content key unconditionally,
# for a pipeline that never captures content (span, spanevent or log
# context):
#
#     "transform/genai_content_strip" = {
#         error_mode = "ignore"
#         trace_statements = [{context = "span", statements = forge.GENAI_CONTENT_STRIP_STATEMENTS}]
#     }
#
# GENAI_CONTENT_VERSION is the table's version (conventions.ContentVersion).

GENAI_CONTENT_VERSION: int = 1

GENAI_CONTENT_MESSAGES_KEY_PATTERNS: [str] = [
    '^gen_ai[.]input[.]messages$'
    '^gen_ai[.]output[.]messages$'
    '^gen_ai[.]system_instructions$'
    '^gen_ai[.]prompt$'
    '^gen_ai[.]completion$'
    '^llm[.]input_messages[.]'
    '^llm[.]output_messages[.]'
    '^input[.]value$'
    '^output[.]value$'
    '^llm[.]prompts([.]|$)'
    '^llm[.]prompt_template[.](template|variables)$'
    '^retrieval[.]documents[.]'
    '^reranker[.](input|output)_documents[.]'
    '^embedding[.]embeddings[.][0-9]+[.]embedding[.]text$'
    '^gen_ai[.]prompt[.][0-9]+[.]'
    '^gen_ai[.]completion[.][0-9]+[.]'
    '^traceloop[.]entity[.]input$'
    '^traceloop[.]entity[.]output$'
    '^langfuse[.]observation[.]input$'
    '^langfuse[.]observation[.]output$'
    '^langfuse[.]trace[.]input$'
    '^langfuse[.]trace[.]output$'
    '^ai[.]prompt([.]messages)?$'
    '^ai[.]response[.](text|object|toolCalls)$'
]

GENAI_CONTENT_TOOL_IO_KEY_PATTERNS: [str] = [
    '^gen_ai[.]tool[.]call[.]arguments$'
    '^gen_ai[.]tool[.]call[.]result$'
    '^ai[.]toolCall[.](args|result)$'
]

GENAI_CONTENT_STRIP_STATEMENTS: [str] = [
    'delete_matching_keys(attributes, "^gen_ai[.]input[.]messages$")'
    'delete_matching_keys(attributes, "^gen_ai[.]output[.]messages$")'
    'delete_matching_keys(attributes, "^gen_ai[.]system_instructions$")'
    'delete_matching_keys(attributes, "^gen_ai[.]prompt$")'
    'delete_matching_keys(attributes, "^gen_ai[.]completion$")'
    'delete_matching_keys(attributes, "^gen_ai[.]tool[.]call[.]arguments$")'
    'delete_matching_keys(attributes, "^gen_ai[.]tool[.]call[.]result$")'
    'delete_matching_keys(attributes, "^llm[.]input_messages[.]")'
    'delete_matching_keys(attributes, "^llm[.]output_messages[.]")'
    'delete_matching_keys(attributes, "^input[.]value$")'
    'delete_matching_keys(attributes, "^output[.]value$")'
    'delete_matching_keys(attributes, "^llm[.]prompts([.]|$)")'
    'delete_matching_keys(attributes, "^llm[.]prompt_template[.](template|variables)$")'
    'delete_matching_keys(attributes, "^retrieval[.]documents[.]")'
    'delete_matching_keys(attributes, "^reranker[.](input|output)_documents[.]")'
    'delete_matching_keys(attributes, "^embedding[.]embeddings[.][0-9]+[.]embedding[.]text$")'
    'delete_matching_keys(attributes, "^gen_ai[.]prompt[.][0-9]+[.]")'
    'delete_matching_keys(attributes, "^gen_ai[.]completion[.][0-9]+[.]")'
    'delete_matching_keys(attributes, "^traceloop[.]entity[.]input$")'
    'delete_matching_keys(attributes, "^traceloop[.]entity[.]output$")'
    'delete_matching_keys(attributes, "^langfuse[.]observation[.]input$")'
    'delete_matching_keys(attributes, "^langfuse[.]observation[.]output$")'
    'delete_matching_keys(attributes, "^langfuse[.]trace[.]input$")'
    'delete_matching_keys(attributes, "^langfuse[.]trace[.]output$")'
    'delete_matching_keys(attributes, "^ai[.]prompt([.]messages)?$")'
    'delete_matching_keys(attributes, "^ai[.]response[.](text|object|toolCalls)$")'
    'delete_matching_keys(attributes, "^ai[.]toolCall[.](args|result)$")'
]
