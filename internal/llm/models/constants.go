// Copyright (c) 2025 Reliant Labs
// Model ID constants - used throughout the codebase
package models

// Claude/Anthropic model IDs
const (
	Claude45Haiku  ModelID = "claude-4.5-haiku"
	Claude55Haiku  ModelID = "claude-5.5-haiku"
	Claude45Sonnet ModelID = "claude-4.5-sonnet"
	Claude46Sonnet ModelID = "claude-4.6-sonnet"
	Claude45Opus   ModelID = "claude-4.5-opus"
	Claude46Opus   ModelID = "claude-4.6-opus"
	Claude48Opus   ModelID = "claude-4.8-opus"
	Claude5Sonnet  ModelID = "claude-5-sonnet"
	Claude55Sonnet ModelID = "claude-5.5-sonnet"
	Claude5Fable   ModelID = "claude-5-fable"
	Claude51Fable  ModelID = "claude-5.1-fable"
	Claude52Fable  ModelID = "claude-5.2-fable"
	Claude5Opus    ModelID = "claude-5-opus"
	Claude55Opus   ModelID = "claude-5.5-opus"
	Claude56Opus   ModelID = "claude-5.6-opus"
	Claude56Sonnet ModelID = "claude-5.6-sonnet"
)

// OpenAI/GPT model IDs
const (
	GPT52      ModelID = "gpt-5.2"
	GPT5Mini   ModelID = "gpt-5-mini"
	GPT54Mini  ModelID = "gpt-5.4-mini"
	GPT52Pro   ModelID = "gpt-5.2-pro"
	GPT54      ModelID = "gpt-5.4"
	GPT54Pro   ModelID = "gpt-5.4-pro"
	GPT55      ModelID = "gpt-5.5"
	GPT63Astra ModelID = "gpt-6.3-astra"
	GPT62Astra ModelID = "gpt-6.2-astra"
	GPT62Sol   ModelID = "gpt-6.2-sol"
	GPT61Astra ModelID = "gpt-6.1-astra"
	GPT61Sol   ModelID = "gpt-6.1-sol"
	GPT61Terra ModelID = "gpt-6.1-terra"
	GPT6Astra  ModelID = "gpt-6-astra"
	GPT6Sol    ModelID = "gpt-6-sol"
	GPT6Terra  ModelID = "gpt-6-terra"
	GPT6Luna   ModelID = "gpt-6-luna"
	GPT56Sol   ModelID = "gpt-5.6-sol"
	GPT56Luna  ModelID = "gpt-5.6-luna"
	GPT56Terra ModelID = "gpt-5.6-terra"
	GPT52Codex ModelID = "gpt-5.2-codex"
	GPT53Codex ModelID = "gpt-5.3-codex"
)

// Google/Gemini model IDs
const (
	Gemini31ProPreview            ModelID = "gemini-3.1-pro-preview"
	Gemini31ProPreviewCustomTools ModelID = "gemini-3.1-pro-preview-customtools"
	Gemini3FlashPreview           ModelID = "gemini-3-flash-preview"
	Gemini38Flash                 ModelID = "gemini-3.8-flash"
	Gemini37Flash                 ModelID = "gemini-3.7-flash"
	Gemini36Flash                 ModelID = "gemini-3.6-flash"
	Gemini35Flash                 ModelID = "gemini-3.5-flash"
	Gemini25Pro                   ModelID = "gemini-2.5-pro"
	Gemini25Flash                 ModelID = "gemini-2.5-flash"
	Gemini25FlashLite             ModelID = "gemini-2.5-flash-lite"
)

// Vertex AI model IDs
const (
	VertexGemini38Flash  ModelID = "vertex-gemini-3.8-flash"
	VertexClaude45Sonnet ModelID = "vertex-claude-4.5-sonnet"
	VertexClaude46Opus   ModelID = "vertex-claude-4.6-opus"
	VertexClaude45Haiku  ModelID = "vertex-claude-4.5-haiku"
	VertexClaude55Haiku  ModelID = "vertex-claude-5.5-haiku"
	VertexClaude48Opus   ModelID = "vertex-claude-4.8-opus"
	VertexClaude5Sonnet  ModelID = "vertex-claude-5-sonnet"
	VertexClaude55Sonnet ModelID = "vertex-claude-5.5-sonnet"
	VertexClaude5Fable   ModelID = "vertex-claude-5-fable"
	VertexClaude51Fable  ModelID = "vertex-claude-5.1-fable"
	VertexClaude52Fable  ModelID = "vertex-claude-5.2-fable"
	VertexClaude5Opus    ModelID = "vertex-claude-5-opus"
	VertexClaude55Opus   ModelID = "vertex-claude-5.5-opus"
	VertexClaude56Opus   ModelID = "vertex-claude-5.6-opus"
	VertexClaude56Sonnet ModelID = "vertex-claude-5.6-sonnet"
)

// Test/Mock model IDs
const (
	MockModel         ModelID = "mock"
	TinyContextModel  ModelID = "tiny-context"
	SmallContextModel ModelID = "small-context"
)
