package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
)

type antigravityContentAndForms struct {
	Files      map[string]string
	Parameters struct {
		Attachments            []agent.ContentBlock `json:"antigravityPromptAttachments"`
		QuestionCount          int                  `json:"questionCount"`
		Effort                 string
		TargetEffort           string
		MarkerContent          string
		AdditionalSystemPrompt struct {
			Open   string
			Resume string
		}
	}
	Answers struct {
		Text string   `json:"antigravityExpectedText"`
		Form []string `json:"antigravityFormAnswers"`
	}
}

func (s antigravityContentAndForms) expectedTurns(caseID string) ([]string, error) {
	switch caseID {
	case "SDK-CASE-002", "SDK-CASE-003", "SDK-CASE-004":
		shapes := map[string][]string{
			"SDK-CASE-002": {"image"},
			"SDK-CASE-003": {"resource"},
			"SDK-CASE-004": {"image", "text"},
		}
		var types []string
		for _, block := range s.Parameters.Attachments {
			switch {
			case block.Image != nil:
				types = append(types, "image")
			case block.EmbeddedResource != nil:
				types = append(types, "resource")
			case block.Text != nil:
				types = append(types, "text")
			default:
				return nil, errors.New("unexpected Antigravity attachment type")
			}
		}
		// Keep the original block order when replaying a frozen mixed recording.
		legacyMixed := caseID == "SDK-CASE-004" && slices.Equal(types, []string{"image", "resource", "text"})
		if (!slices.Equal(types, shapes[caseID]) && !legacyMixed) || s.Answers.Text == "" {
			return nil, errors.New("invalid Antigravity structured input")
		}
		return []string{s.Answers.Text}, nil
	case "SDK-CASE-014", "SDK-CASE-015":
		if len(s.Answers.Form) != s.Parameters.QuestionCount || len(s.Answers.Form) == 0 || slices.Contains(s.Answers.Form, "") {
			return nil, errors.New("invalid Antigravity form answers")
		}
		return []string{strings.Join(s.Answers.Form, "|")}, nil
	default:
		return nil, errors.New("unsupported Antigravity case")
	}
}

func antigravityFreeTextAnswer(schema map[string]any, answers []string) (agent.FormAnswer, error) {
	properties, _ := schema["properties"].(map[string]any)
	if schema["type"] != "object" || len(properties) != len(answers)*2 {
		return agent.FormAnswer{}, errors.New("unexpected number of Antigravity form fields")
	}
	fields := make(map[string]any, len(answers))
	for index, value := range answers {
		key := "q" + strconv.Itoa(index+1)
		otherKey := key + "_other"
		choice, _ := properties[key].(map[string]any)
		other, _ := properties[otherKey].(map[string]any)
		_, titled := choice["title"].(string)
		choices, _ := choice["oneOf"].([]any)
		_, hasOneOf := other["oneOf"]
		_, hasEnum := other["enum"]
		if choice["type"] != "string" || !titled || len(choices) < 2 ||
			other["type"] != "string" || hasOneOf || hasEnum {
			return agent.FormAnswer{}, fmt.Errorf("missing native free-text field for %s", key)
		}
		fields[otherKey] = value
	}
	return agent.FormAnswer{Outcome: agent.FormAccept, Content: fields}, nil
}
