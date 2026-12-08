package ports

import "context"

type AgentProfile string

const (
	AgentDuplicate   AgentProfile = "duplicate-agent"
	AgentMerge       AgentProfile = "merge-agent"
	AgentFactChecker AgentProfile = "fact-checker-agent"
	AgentEditor      AgentProfile = "editor-agent"
	AgentFormatter   AgentProfile = "formatter-agent"
	AgentPublisher   AgentProfile = "publisher-agent"
	AgentMemory      AgentProfile = "memory-agent"
)

type AIRequest struct {
	Profile        AgentProfile
	SystemPrompt   string
	UserPrompt     string
	JSONSchemaHint string
	Temperature    float64
}

type AIOrchestrator interface {
	Embed(ctx context.Context, text string) ([]float32, error)
	CompleteJSON(ctx context.Context, req AIRequest) (string, error)
}
