package agentcodex

import (
	"encoding/json"

	"github.com/zoumo/agent-sdk-go/agent"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
)

type itemHeader struct {
	nativeType, id             string
	startedAtMs, completedAtMs ct.Optional[int64]
}

type parsedThreadItem struct {
	itemHeader
	clientID         string
	textContent      []agent.ContentBlock
	phase            string
	unsupportedInput *string
	reasoningParts   []string
	reasoningSource  string
	tool             *unifiedToolItem
}

func parseThreadItem(item ct.ThreadItem) parsedThreadItem {
	if native := item.UserMessage; native != nil {
		header := itemHeader{"userMessage", native.ID, native.StartedAtMs, native.CompletedAtMs}
		parsed := parseUserMessage(header, native.Content)
		parsed.clientID = native.ClientID.ValueOr("")
		return parsed
	}
	if native := item.HookPrompt; native != nil {
		header := itemHeader{"hookPrompt", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return parsedThreadItem{itemHeader: header}
	}
	if native := item.AgentMessage; native != nil {
		header := itemHeader{"agentMessage", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return parsedThreadItem{itemHeader: header, textContent: []agent.ContentBlock{textBlock(native.Text)}, phase: string(native.Phase.ValueOr(""))}
	}
	if native := item.FunctionCallOutput; native != nil {
		header := itemHeader{"functionCallOutput", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return header.withTool(functionTool(native))
	}
	if native := item.Plan; native != nil {
		header := itemHeader{"plan", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return parsedThreadItem{itemHeader: header}
	}
	if native := item.Reasoning; native != nil {
		header := itemHeader{"reasoning", native.ID, native.StartedAtMs, native.CompletedAtMs}
		if summary := native.Summary.ValueOr(nil); len(summary) != 0 {
			return parsedThreadItem{itemHeader: header, reasoningParts: summary, reasoningSource: "summary"}
		}
		return parsedThreadItem{itemHeader: header, reasoningParts: native.Content.ValueOr(nil), reasoningSource: "content"}
	}
	if native := item.CommandExecution; native != nil {
		header := itemHeader{"commandExecution", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return header.withTool(commandTool(native))
	}
	if native := item.FileChange; native != nil {
		header := itemHeader{"fileChange", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return header.withTool(fileChangeTool(native))
	}
	if native := item.MCPToolCall; native != nil {
		header := itemHeader{"mcpToolCall", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return header.withTool(mcpTool(native))
	}
	if native := item.DynamicToolCall; native != nil {
		header := itemHeader{"dynamicToolCall", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return header.withTool(dynamicTool(native))
	}
	if native := item.CollabAgentToolCall; native != nil {
		header := itemHeader{"collabAgentToolCall", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return header.withTool(collabTool(native))
	}
	if native := item.SubAgentActivity; native != nil {
		header := itemHeader{"subAgentActivity", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return parsedThreadItem{itemHeader: header}
	}
	if native := item.WebSearch; native != nil {
		header := itemHeader{"webSearch", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return header.withTool(webSearchTool(native))
	}
	if native := item.ImageView; native != nil {
		header := itemHeader{"imageView", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return header.withTool(imageViewTool(native))
	}
	if native := item.Sleep; native != nil {
		header := itemHeader{"sleep", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return header.withTool(sleepTool(native))
	}
	if native := item.ImageGeneration; native != nil {
		header := itemHeader{"imageGeneration", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return header.withTool(imageGenerationTool(native))
	}
	if native := item.EnteredReviewMode; native != nil {
		header := itemHeader{"enteredReviewMode", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return parsedThreadItem{itemHeader: header}
	}
	if native := item.ExitedReviewMode; native != nil {
		header := itemHeader{"exitedReviewMode", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return parsedThreadItem{itemHeader: header}
	}
	if native := item.ContextCompaction; native != nil {
		header := itemHeader{"contextCompaction", native.ID, native.StartedAtMs, native.CompletedAtMs}
		return parsedThreadItem{itemHeader: header}
	}
	var unknown struct {
		Type          string             `json:"type"`
		ID            string             `json:"id"`
		StartedAtMs   ct.Optional[int64] `json:"startedAtMs"`
		CompletedAtMs ct.Optional[int64] `json:"completedAtMs"`
	}
	if len(item.Unknown) != 0 {
		_ = json.Unmarshal(item.Unknown, &unknown)
	}
	return parsedThreadItem{itemHeader: itemHeader{nativeType: unknown.Type, id: unknown.ID, startedAtMs: unknown.StartedAtMs, completedAtMs: unknown.CompletedAtMs}}
}

func (header itemHeader) withTool(tool unifiedToolItem) parsedThreadItem {
	if tool.name == "" {
		tool.name = header.nativeType
	}
	return parsedThreadItem{itemHeader: header, tool: &tool}
}

func parseUserMessage(header itemHeader, inputs []ct.UserInput) parsedThreadItem {
	item := parsedThreadItem{itemHeader: header}
	item.textContent = make([]agent.ContentBlock, 0, len(inputs))
	for _, input := range inputs {
		if input.Text == nil || len(input.Unknown) != 0 {
			if item.unsupportedInput == nil {
				item.unsupportedInput = new(userInputType(input))
			}
			continue
		}
		item.textContent = append(item.textContent, textBlock(input.Text.Text))
	}
	return item
}

func (item parsedThreadItem) textMessage() agent.Payload {
	if item.nativeType == "userMessage" {
		return agent.UserMessage{MessageID: item.id, Content: item.textContent}
	}
	return agent.AgentMessage{MessageID: item.id, Content: item.textContent, Phase: item.phase}
}

func thinkingMessage(id string, parts []string) agent.AgentThinking {
	content := make([]agent.ContentBlock, 0, len(parts))
	for _, text := range parts {
		content = append(content, textBlock(text))
	}
	return agent.AgentThinking{MessageID: id, Content: content}
}

func textBlock(text string) agent.ContentBlock {
	return agent.ContentBlock{Text: &agent.ContentBlockText{Text: text}}
}

func userInputType(input ct.UserInput) string {
	switch {
	case input.Image != nil:
		return string(input.Image.Type)
	case input.LocalImage != nil:
		return string(input.LocalImage.Type)
	case input.Audio != nil:
		return string(input.Audio.Type)
	case input.LocalAudio != nil:
		return string(input.LocalAudio.Type)
	case input.Skill != nil:
		return string(input.Skill.Type)
	case input.Mention != nil:
		return string(input.Mention.Type)
	default:
		var tagged struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(input.Unknown, &tagged)
		return tagged.Type
	}
}
