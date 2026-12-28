package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// claudeLLM calls the Claude Messages API with streaming. It is used only
// when ANTHROPIC_API_KEY is set; tests never use it.
type claudeLLM struct {
	client anthropic.Client
	model  string
}

func newClaudeLLM(apiKey, model string) *claudeLLM {
	return &claudeLLM{client: anthropic.NewClient(option.WithAPIKey(apiKey)), model: model}
}

func (c *claudeLLM) Complete(ctx context.Context, req LLMRequest, onDelta func(string)) (string, error) {
	messages := []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(req.User))}
	if req.Feedback != "" {
		// Repair round: show the model its rejected answer and the reason.
		messages = append(messages,
			anthropic.NewAssistantMessage(anthropic.NewTextBlock(req.Previous)),
			anthropic.NewUserMessage(anthropic.NewTextBlock(
				"Your previous answer was rejected by the backend validator: "+req.Feedback+
					"\nReturn a corrected JSON object only.")))
	}

	stream := c.client.Messages.NewStreaming(ctx, anthropic.MessageNewParams{
		Model:        c.model,
		MaxTokens:    16000,
		System:       []anthropic.TextBlockParam{{Text: req.System}},
		Messages:     messages,
		OutputConfig: anthropic.OutputConfigParam{Effort: anthropic.OutputConfigEffortLow},
	})
	defer stream.Close()

	var msg anthropic.Message
	var text strings.Builder
	for stream.Next() {
		event := stream.Current()
		if err := msg.Accumulate(event); err != nil {
			return "", err
		}
		if e, ok := event.AsAny().(anthropic.ContentBlockDeltaEvent); ok {
			if d, ok := e.Delta.AsAny().(anthropic.TextDelta); ok {
				text.WriteString(d.Text)
				if onDelta != nil {
					onDelta(d.Text)
				}
			}
		}
	}
	if err := stream.Err(); err != nil {
		return "", err
	}
	switch msg.StopReason {
	case anthropic.StopReasonRefusal:
		return "", fmt.Errorf("model declined the request")
	case anthropic.StopReasonMaxTokens:
		return "", fmt.Errorf("model answer was cut off (max_tokens)")
	}
	return text.String(), nil
}
