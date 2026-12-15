package localcontext

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// Input modes for generation. Normalized is the default: harness transcripts
// are reduced to conversation text plus short excerpts of tool traffic.
const (
	GenerationInputNormalized = "normalized"
	GenerationInputRaw        = "raw"
	// NormalizerVersion identifies the normalization rules. Bump it when the
	// rules change what is sent, so derivations made with older rules are not
	// treated as current.
	NormalizerVersion = "v1"
)

// GenerationInputParameter is the provenance value for an input mode, such
// as "normalized/v1" or "raw".
func GenerationInputParameter(mode string) string {
	if mode == GenerationInputNormalized {
		return mode + "/" + NormalizerVersion
	}
	return mode
}

const (
	// toolExcerptBytes is the head and tail kept from each tool call input,
	// tool result, or attachment.
	toolExcerptBytes = 512
	// genericStringBytes caps any single string in a harness format that is
	// not parsed message by message (OpenCode, Pi, unknown JSON).
	genericStringBytes = 4096
)

// skipForNormalizedGeneration reports whether a file under the context root is
// left out of normalized generation input. Claude stores large tool outputs
// under <session>/tool-results/; the transcript already references them.
func skipForNormalizedGeneration(relative string) bool {
	parts := strings.Split(relative, "/")
	return slices.Contains(parts[:len(parts)-1], "tool-results")
}

// normalizeForGeneration converts a captured file to the text sent to the
// generator. Files in formats it does not understand are returned unchanged.
func normalizeForGeneration(relative string, data []byte) []byte {
	parts := strings.Split(relative, "/")
	if len(parts) < 3 || parts[0] != "harnesses" {
		return data
	}
	harness := parts[1]
	extension := path.Ext(relative)
	switch {
	case harness == "claude" && extension == ".jsonl":
		return normalizeJSONLines(data, claudeRecordText)
	case harness == codexHarness && extension == ".jsonl":
		return normalizeJSONLines(data, codexRecordText)
	case extension == ".jsonl":
		return normalizeJSONLines(data, genericRecordText)
	case extension == ".json":
		var value any
		if err := json.Unmarshal(data, &value); err != nil {
			return data
		}
		return compactJSON(value)
	}
	return data
}

// normalizeJSONLines applies render to each JSON line. Lines that are not
// JSON are kept, truncated. If no line parses, the file is returned unchanged.
func normalizeJSONLines(data []byte, render func(map[string]any) string) []byte {
	var output bytes.Buffer
	parsed := false
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), len(data)+1)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			output.WriteString(truncateMiddle(string(line), toolExcerptBytes))
			output.WriteByte('\n')
			continue
		}
		parsed = true
		if text := render(record); text != "" {
			output.WriteString(text)
			if !strings.HasSuffix(text, "\n") {
				output.WriteByte('\n')
			}
		}
	}
	if scanner.Err() != nil || !parsed {
		return data
	}
	return output.Bytes()
}

// claudeRecordText renders one Claude Code transcript line. It keeps user and
// assistant text, excerpts tool calls, tool results, and attachments, and
// drops thinking blocks, signatures, and bookkeeping records.
func claudeRecordText(record map[string]any) string {
	recordType, _ := record["type"].(string)
	switch recordType {
	case "user", "assistant":
	case "summary":
		if summary, _ := record["summary"].(string); summary != "" {
			return "[summary] " + summary
		}
		return ""
	case "attachment":
		if attachment, ok := record["attachment"]; ok {
			return "[attachment] " + truncateMiddle(string(compactJSON(attachment)), toolExcerptBytes)
		}
		return ""
	default:
		return ""
	}
	message, _ := record["message"].(map[string]any)
	if message == nil {
		return ""
	}
	role, _ := message["role"].(string)
	if role == "" {
		role = recordType
	}
	if content, ok := message["content"].(string); ok {
		return labeled(role, content)
	}
	blocks, _ := message["content"].([]any)
	var lines []string
	for _, item := range blocks {
		block, _ := item.(map[string]any)
		if block == nil {
			continue
		}
		switch blockType, _ := block["type"].(string); blockType {
		case "text":
			if text, _ := block["text"].(string); strings.TrimSpace(text) != "" {
				lines = append(lines, labeled(role, text))
			}
		case "tool_use":
			name, _ := block["name"].(string)
			lines = append(lines, fmt.Sprintf("[tool_use %s] %s", name, truncateMiddle(string(compactJSON(block["input"])), toolExcerptBytes)))
		case "tool_result":
			lines = append(lines, "[tool_result] "+truncateMiddle(claudeToolResultText(block["content"]), toolExcerptBytes))
		case "thinking", "redacted_thinking":
		case "image", "document":
			lines = append(lines, fmt.Sprintf("[%s omitted]", blockType))
		default:
			lines = append(lines, fmt.Sprintf("[%s] %s", blockType, truncateMiddle(string(compactJSON(block)), toolExcerptBytes)))
		}
	}
	return strings.Join(lines, "\n")
}

func claudeToolResultText(content any) string {
	switch value := content.(type) {
	case string:
		return value
	case []any:
		var parts []string
		for _, item := range value {
			block, _ := item.(map[string]any)
			if text, ok := block["text"].(string); ok {
				parts = append(parts, text)
			} else if blockType, _ := block["type"].(string); blockType != "" {
				parts = append(parts, "["+blockType+" omitted]")
			}
		}
		return strings.Join(parts, "\n")
	case nil:
		return ""
	default:
		return string(compactJSON(value))
	}
}

// codexRecordText renders one Codex rollout line. It keeps user and assistant
// messages, excerpts function calls and outputs, and drops reasoning,
// developer instructions, and event records that duplicate response items.
func codexRecordText(record map[string]any) string {
	if recordType, _ := record["type"].(string); recordType != "response_item" {
		return ""
	}
	payload, _ := record["payload"].(map[string]any)
	if payload == nil {
		return ""
	}
	switch payloadType, _ := payload["type"].(string); payloadType {
	case "message":
		role, _ := payload["role"].(string)
		if role != "user" && role != "assistant" {
			return ""
		}
		var lines []string
		items, _ := payload["content"].([]any)
		for _, item := range items {
			block, _ := item.(map[string]any)
			if text, _ := block["text"].(string); strings.TrimSpace(text) != "" {
				lines = append(lines, labeled(role, text))
			}
		}
		return strings.Join(lines, "\n")
	case "function_call", "custom_tool_call":
		name, _ := payload["name"].(string)
		input := payload["arguments"]
		if input == nil {
			input = payload["input"]
		}
		return fmt.Sprintf("[tool_use %s] %s", name, truncateMiddle(stringOrJSON(input), toolExcerptBytes))
	case "function_call_output", "custom_tool_call_output":
		return "[tool_result] " + truncateMiddle(stringOrJSON(payload["output"]), toolExcerptBytes)
	case "reasoning":
		return ""
	default:
		return "[" + payloadType + "] " + truncateMiddle(string(compactJSON(payload)), toolExcerptBytes)
	}
}

// genericRecordText keeps a JSON line with reasoning dropped and long strings
// truncated, for JSONL formats without a dedicated renderer.
func genericRecordText(record map[string]any) string {
	return string(compactJSON(record))
}

// compactJSON serializes value after dropping reasoning content and signatures
// and truncating long strings.
func compactJSON(value any) []byte {
	data, err := json.Marshal(compactValue(value))
	if err != nil {
		return nil
	}
	return data
}

var droppedJSONKeys = map[string]bool{
	"signature": true, "thinkingSignature": true, "encrypted_content": true, "encryptedContent": true,
}

var droppedJSONTypes = map[string]bool{
	"thinking": true, "redacted_thinking": true, "reasoning": true,
}

func compactValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			if droppedJSONKeys[key] {
				continue
			}
			if object, ok := item.(map[string]any); ok {
				if objectType, _ := object["type"].(string); droppedJSONTypes[objectType] {
					continue
				}
			}
			result[key] = compactValue(item)
		}
		return result
	case []any:
		result := make([]any, 0, len(typed))
		for _, item := range typed {
			if object, ok := item.(map[string]any); ok {
				if objectType, _ := object["type"].(string); droppedJSONTypes[objectType] {
					continue
				}
			}
			result = append(result, compactValue(item))
		}
		return result
	case string:
		return truncateMiddle(typed, genericStringBytes/2)
	default:
		return value
	}
}

func stringOrJSON(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return string(compactJSON(value))
}

func labeled(role, text string) string {
	return "[" + role + "] " + strings.TrimSpace(text)
}

// truncateMiddle keeps keep bytes from each end of value and replaces the
// rest with a marker. Cuts never split a UTF-8 sequence.
func truncateMiddle(value string, keep int) string {
	if len(value) <= 2*keep+64 {
		return value
	}
	head := keep
	for head > 0 && !utf8.RuneStart(value[head]) {
		head--
	}
	tail := len(value) - keep
	for tail < len(value) && !utf8.RuneStart(value[tail]) {
		tail++
	}
	return fmt.Sprintf("%s … [truncated %d bytes] … %s", value[:head], tail-head, value[tail:])
}
