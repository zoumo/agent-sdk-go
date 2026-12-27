package corpus

import (
	"bytes"
	"encoding/json"
	"strings"
)

type piModelAliasMessage struct {
	Role     string          `json:"role"`
	Provider json.RawMessage `json:"provider"`
}

type piModelAliasEntry struct {
	Type     string              `json:"type"`
	Provider json.RawMessage     `json:"provider"`
	Message  piModelAliasMessage `json:"message"`
}

type piModelAliasTreeNode struct {
	Entry    piModelAliasEntry      `json:"entry"`
	Children []piModelAliasTreeNode `json:"children"`
}

type piModelAliasEvent struct {
	Type     string                `json:"type"`
	Command  string                `json:"command"`
	Success  bool                  `json:"success"`
	Provider json.RawMessage       `json:"provider"`
	ModelID  string                `json:"modelId"`
	Message  piModelAliasMessage   `json:"message"`
	Messages []piModelAliasMessage `json:"messages"`
	Data     struct {
		ID       string          `json:"id"`
		Provider json.RawMessage `json:"provider"`
		Model    struct {
			Provider json.RawMessage `json:"provider"`
		} `json:"model"`
		Entries  []piModelAliasEntry    `json:"entries"`
		Messages []piModelAliasMessage  `json:"messages"`
		Tree     []piModelAliasTreeNode `json:"tree"`
	} `json:"data"`
}

type piModelAliasFrame struct {
	Direction string            `json:"direction"`
	Wire      piModelAliasEvent `json:"wire"`
}

// Count only the known occurrences of a Pi model alias in typed routing
// metadata.
// Additional occurrences, including in request or response text, fail the scan.
func piModelAliasMetadata(path string, data []byte, alias string) int {
	switch {
	case path == "raw/manifest.json" || path == "remote-probe/raw/manifest.json":
		var manifest struct {
			Native struct {
				Args []json.RawMessage `json:"args"`
			} `json:"native"`
		}
		if json.Unmarshal(data, &manifest) != nil {
			return 0
		}
		args := manifest.Native.Args
		count := 0
		for i := 1; i < len(args); i++ {
			var route string
			if string(args[i-1]) == `"--model"` && json.Unmarshal(args[i], &route) == nil && strings.HasPrefix(route, alias+"/") {
				count++
			}
		}
		return count
	case path == "raw/raw.jsonl" || path == "remote-probe/raw/raw.jsonl":
		return countPiModelAliasLines(data, alias, func(frame piModelAliasFrame, alias string) int {
			switch frame.Direction {
			case "c2s":
				if frame.Wire.Type == "set_model" && frame.Wire.ModelID != "" {
					return piProviderAliasCount(frame.Wire.Provider, alias)
				}
			case "s2c":
				return piWireModelAliasCount(frame.Wire, alias)
			}
			return 0
		})
	case strings.HasPrefix(path, "history/") && strings.HasSuffix(path, ".jsonl"):
		return countPiModelAliasLines(data, alias, piHistoryModelAliasCount)
	default:
		return 0
	}
}

func countPiModelAliasLines[T any](data []byte, alias string, count func(T, string) int) int {
	total := 0
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		hasLiteralAlias := bytes.Contains(line, []byte(alias))
		if !hasLiteralAlias && !bytes.ContainsRune(line, '\\') {
			continue
		}
		var value T
		if json.Unmarshal(line, &value) != nil {
			if hasLiteralAlias {
				return 0
			}
			continue
		}
		total += count(value, alias)
	}
	return total
}

func piWireModelAliasCount(wire piModelAliasEvent, alias string) int {
	switch wire.Type {
	case "response":
		if !wire.Success {
			return 0
		}
		switch wire.Command {
		case "get_state":
			return piProviderAliasCount(wire.Data.Model.Provider, alias)
		case "set_model":
			if wire.Data.ID != "" {
				return piProviderAliasCount(wire.Data.Provider, alias)
			}
		case "get_entries":
			count := 0
			for _, entry := range wire.Data.Entries {
				count += piHistoryModelAliasCount(entry, alias)
			}
			return count
		case "get_messages":
			return piMessagesModelAliasCount(wire.Data.Messages, alias)
		case "get_tree":
			return piTreeModelAliasCount(wire.Data.Tree, alias)
		}
	case "message_start", "message_update", "message_end", "turn_end":
		return piMessageModelAliasCount(wire.Message, alias)
	case "agent_end":
		return piMessagesModelAliasCount(wire.Messages, alias)
	}
	return 0
}

func piHistoryModelAliasCount(entry piModelAliasEntry, alias string) int {
	switch entry.Type {
	case "model_change":
		return piProviderAliasCount(entry.Provider, alias)
	case "message":
		return piMessageModelAliasCount(entry.Message, alias)
	}
	return 0
}

func piTreeModelAliasCount(nodes []piModelAliasTreeNode, alias string) int {
	count := 0
	for _, node := range nodes {
		count += piHistoryModelAliasCount(node.Entry, alias)
		count += piTreeModelAliasCount(node.Children, alias)
	}
	return count
}

func piMessagesModelAliasCount(messages []piModelAliasMessage, alias string) int {
	count := 0
	for _, message := range messages {
		count += piMessageModelAliasCount(message, alias)
	}
	return count
}

func piMessageModelAliasCount(message piModelAliasMessage, alias string) int {
	if message.Role == "assistant" {
		return piProviderAliasCount(message.Provider, alias)
	}
	return 0
}

func piProviderAliasCount(literal json.RawMessage, alias string) int {
	var provider string
	if json.Unmarshal(literal, &provider) != nil || provider != alias {
		return 0
	}
	return max(1, bytes.Count(literal, []byte(alias)))
}
