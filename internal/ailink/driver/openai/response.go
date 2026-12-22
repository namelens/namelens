package openai

import (
	"fmt"
	"strings"

	"github.com/namelens/namelens/internal/ailink/content"
	"github.com/namelens/namelens/internal/ailink/driver"
)

type chatCompletionResponse struct {
	Choices []choice `json:"choices"`
	Usage   *usage   `json:"usage,omitempty"`
}

type choice struct {
	Message      chatResponseMessage `json:"message"`
	FinishReason string              `json:"finish_reason"`
}

type chatResponseMessage struct {
	Content   string     `json:"content"`
	ToolCalls []toolCall `json:"tool_calls,omitempty"`
}

type toolCall struct {
	ID       string      `json:"id"`
	Type     string      `json:"type"`
	Function *toolInvoke `json:"function,omitempty"`
}

type toolInvoke struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func toDriverResponse(resp *chatCompletionResponse) (*driver.Response, error) {
	if resp == nil || len(resp.Choices) == 0 {
		return nil, fmt.Errorf("empty response choices")
	}

	choice := resp.Choices[0]
	contentBlock := content.ContentBlock{Type: content.ContentTypeText, Text: choice.Message.Content}
	response := &driver.Response{
		Content:      []content.ContentBlock{contentBlock},
		FinishReason: choice.FinishReason,
	}

	if resp.Usage != nil {
		response.Usage = &driver.Usage{
			PromptTokens:     resp.Usage.PromptTokens,
			CompletionTokens: resp.Usage.CompletionTokens,
			TotalTokens:      resp.Usage.TotalTokens,
		}
	}

	if len(choice.Message.ToolCalls) > 0 {
		calls := make([]driver.ToolCall, 0, len(choice.Message.ToolCalls))
		for _, call := range choice.Message.ToolCalls {
			toolCall := driver.ToolCall{ID: call.ID, Type: call.Type}
			if call.Function != nil {
				toolCall.Name = call.Function.Name
				toolCall.Input = map[string]any{"arguments": call.Function.Arguments}
			}
			calls = append(calls, toolCall)
		}
		response.ToolCalls = calls
	}

	return response, nil
}

// responsesAPIResponse is for OpenAI's /v1/responses endpoint.
type responsesAPIResponse struct {
	ID                string                     `json:"id"`
	Status            string                     `json:"status,omitempty"`
	Error             *responsesAPIError         `json:"error,omitempty"`
	IncompleteDetails *responsesIncompleteDetail `json:"incomplete_details,omitempty"`
	Output            []responsesOutputItem      `json:"output"`
	Usage             *responsesUsage            `json:"usage,omitempty"`
}

type responsesAPIError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

type responsesIncompleteDetail struct {
	Reason string `json:"reason,omitempty"`
}

type responsesOutputItem struct {
	Type    string                   `json:"type"`
	Role    string                   `json:"role,omitempty"`
	Content []responsesOutputContent `json:"content,omitempty"`
	Text    string                   `json:"text,omitempty"`
}

type responsesOutputContent struct {
	Type    string `json:"type"`
	Text    string `json:"text,omitempty"`
	Refusal string `json:"refusal,omitempty"`
}

type responsesUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

func toDriverResponseFromResponses(resp *responsesAPIResponse) (*driver.Response, error) {
	if resp == nil {
		return nil, fmt.Errorf("empty response output")
	}

	if status := strings.TrimSpace(resp.Status); status != "" && status != "completed" {
		if resp.Error != nil && strings.TrimSpace(resp.Error.Message) != "" {
			return nil, fmt.Errorf("response %s: %s", status, strings.TrimSpace(resp.Error.Message))
		}
		if resp.IncompleteDetails != nil && strings.TrimSpace(resp.IncompleteDetails.Reason) != "" {
			return nil, fmt.Errorf("response %s: %s", status, strings.TrimSpace(resp.IncompleteDetails.Reason))
		}
		return nil, fmt.Errorf("response did not complete: status=%s", status)
	}

	if len(resp.Output) == 0 {
		return nil, fmt.Errorf("empty response output")
	}

	var textParts []string
	var refusals []string
	for _, item := range resp.Output {
		switch item.Type {
		case "message":
			for _, c := range item.Content {
				switch c.Type {
				case "output_text":
					if c.Text != "" {
						textParts = append(textParts, c.Text)
					}
				case "refusal":
					if c.Refusal != "" {
						refusals = append(refusals, c.Refusal)
					}
				}
			}
			if item.Text != "" {
				textParts = append(textParts, item.Text)
			}
		case "text":
			if item.Text != "" {
				textParts = append(textParts, item.Text)
			}
		}
	}

	if len(textParts) == 0 && len(refusals) > 0 {
		return nil, fmt.Errorf("model refused request: %s", strings.Join(refusals, "; "))
	}

	response := &driver.Response{
		Content:      []content.ContentBlock{{Type: content.ContentTypeText, Text: strings.Join(textParts, "\n")}},
		FinishReason: "stop",
	}

	if resp.Usage != nil {
		response.Usage = &driver.Usage{
			PromptTokens:     resp.Usage.InputTokens,
			CompletionTokens: resp.Usage.OutputTokens,
			TotalTokens:      resp.Usage.TotalTokens,
		}
	}

	return response, nil
}
