package agentopencode

import (
	"encoding/json"
	"math"
	"slices"
	"unicode/utf16"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

// The SSE field union includes conditional and external inputs which cannot
// be answered by a flat JSON object. Project only self-contained fields.
type formField struct {
	Key, Type, Title, Description            string
	Required, Custom, Hidden                 bool
	When                                     json.RawMessage
	Format, Pattern                          *string
	MinLength, MaxLength, MinItems, MaxItems *int
	Minimum, Maximum                         *float64
	Options                                  []struct{ Value, Label string }
}

func formSchema(fields []formField) map[string]any {
	if len(fields) == 0 {
		return nil
	}
	props := map[string]any{}
	var required []string
	for _, f := range fields {
		if f.Key == "" || props[f.Key] != nil || f.Hidden || f.When != nil || f.Format != nil || f.Pattern != nil {
			return nil
		}
		p := map[string]any{"type": f.Type}
		if f.Required {
			required = append(required, f.Key)
		}
		if f.Title != "" {
			p["title"] = f.Title
		}
		if f.Description != "" {
			p["description"] = f.Description
		}
		props[f.Key] = p
		switch f.Type {
		case "boolean":
		case "number", "integer":
			if f.Minimum != nil {
				p["minimum"] = *f.Minimum
			}
			if f.Maximum != nil {
				p["maximum"] = *f.Maximum
			}
		case "string":
			if f.Required {
				p["minLength"] = 1
			}
			if f.MinLength != nil && (!f.Required || *f.MinLength > 0) {
				p["minLength"] = *f.MinLength
			}
			if f.MaxLength != nil {
				p["maxLength"] = *f.MaxLength
			}
		case "multiselect":
			p["type"] = "array"
			if f.Required {
				p["minItems"] = 1
			}
			if f.MinItems != nil && (!f.Required || *f.MinItems > 0) {
				p["minItems"] = *f.MinItems
			}
			if f.MaxItems != nil {
				p["maxItems"] = *f.MaxItems
			}
			items := map[string]any{"type": "string"}
			p["items"] = items
			p = items
		default:
			return nil
		}
		if f.Options != nil && !f.Custom {
			values := make([]string, len(f.Options))
			for i, option := range f.Options {
				values[i] = option.Value
			}
			p["enum"] = values
		}
	}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func formReply(fields []formField, content map[string]any) (*opencode.FormReply, error) {
	invalid := &agent.Error{Code: agent.ErrorInvalidArgument, Reason: agent.ErrorReasonInvalidFormAnswer}
	raw, err := json.Marshal(content)
	var values map[string]any
	if err != nil || json.Unmarshal(raw, &values) != nil {
		return nil, invalid
	}
	for _, f := range fields {
		value, ok := values[f.Key]
		if !ok && !f.Required {
			continue
		}
		if !f.valid(value) {
			return nil, invalid
		}
		delete(values, f.Key)
	}
	if len(values) > 0 {
		return nil, invalid
	}
	var reply opencode.FormReply
	if json.Unmarshal(raw, &reply.Answer) != nil {
		return nil, invalid
	}
	return &reply, nil
}

func (f formField) valid(value any) bool {
	allowed := func(v any) bool {
		s, ok := v.(string)
		if !ok {
			return false
		}
		return f.Custom || f.Options == nil || slices.ContainsFunc(f.Options, func(option struct{ Value, Label string }) bool { return option.Value == s })
	}
	switch f.Type {
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "integer", "number":
		n, ok := value.(float64)
		return ok && (f.Type != "integer" || math.Trunc(n) == n) && (f.Minimum == nil || n >= *f.Minimum) && (f.Maximum == nil || n <= *f.Maximum)
	case "string":
		if !allowed(value) {
			return false
		}
		n := len(utf16.Encode([]rune(value.(string))))
		return (!f.Required || n > 0) && (f.MinLength == nil || n >= *f.MinLength) && (f.MaxLength == nil || n <= *f.MaxLength)
	case "multiselect":
		items, ok := value.([]any)
		n := len(items)
		if !ok || (f.Required && n == 0) || (f.MinItems != nil && n < *f.MinItems) || (f.MaxItems != nil && n > *f.MaxItems) {
			return false
		}
		for _, v := range items {
			if !allowed(v) {
				return false
			}
		}
		return true
	}
	return false
}
