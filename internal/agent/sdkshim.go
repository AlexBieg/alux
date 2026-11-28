package agent

import (
	"github.com/alexbieg/alux/internal/llm"
	llmanthropic "github.com/alexbieg/alux/internal/llm/anthropic"
	"github.com/anthropics/anthropic-sdk-go"
)

// The SDK-typed history meets the neutral tool specs and results only here.
func sdkTools(specs []llm.ToolSpec) []anthropic.ToolUnionParam { return llmanthropic.Tools(specs) }

func sdkBlocks(bs []llm.Block) []anthropic.ContentBlockParamUnion { return llmanthropic.Blocks(bs) }
