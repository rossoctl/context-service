package localcontext

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func jsonLine(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data) + "\n"
}

func writeContextFile(t *testing.T, root, relative string, data []byte) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// claudeSession returns a Claude Code transcript whose bytes are dominated by
// tool output, thinking, and attachments.
func claudeSession(t *testing.T, toolOutputBytes int) string {
	big := strings.Repeat("slide text ", toolOutputBytes/11)
	return jsonLine(t, map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "Write the launch doc from the decks"}}) +
		jsonLine(t, map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "thinking", "thinking": "SECRET-THINKING " + big, "signature": "SIG-" + big},
			map[string]any{"type": "text", "text": "I will read the decks first."},
			map[string]any{"type": "tool_use", "id": "t1", "name": "Read", "input": map[string]any{"file_path": "/decks/launch.pptx", "blob": big}},
		}}}) +
		jsonLine(t, map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "HEAD-OF-RESULT " + big + " END-OF-RESULT"},
		}}}) +
		jsonLine(t, map[string]any{"type": "attachment", "attachment": map[string]any{"type": "file", "content": big}}) +
		jsonLine(t, map[string]any{"type": "file-history-snapshot", "snapshot": big}) +
		jsonLine(t, map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "text", "text": "Decision: launch ships on Friday."},
		}}})
}

func TestNormalizedClaudeStateKeepsConversationAndTruncatesTools(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "contexts"))
	manifest, err := store.Create("state", "state")
	if err != nil {
		t.Fatal(err)
	}
	session := claudeSession(t, 1<<20)
	writeContextFile(t, manifest.Path, "harnesses/claude/project/abc.jsonl", []byte(session))
	writeContextFile(t, manifest.Path, "harnesses/claude/project/abc/tool-results/r1.txt", []byte(strings.Repeat("x", 1<<20)))
	writeContextFile(t, manifest.Path, "harnesses/claude/project/abc/subagents/agent-1.jsonl", []byte(claudeSession(t, 4096)))

	if _, err := store.StateForGeneration("state", GenerationOptions{MaxTextBytes: 2 << 20, Raw: true}); err == nil {
		t.Fatal("raw input should exceed the limit")
	}
	source, err := store.StateForGeneration("state", GenerationOptions{MaxTextBytes: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	if source.InputMode != GenerationInputNormalized {
		t.Fatalf("input mode = %q", source.InputMode)
	}
	for _, want := range []string{
		"[user] Write the launch doc from the decks",
		"[assistant] I will read the decks first.",
		"[assistant] Decision: launch ships on Friday.",
		"[tool_use Read]", "[tool_result] HEAD-OF-RESULT", "END-OF-RESULT", "[attachment]",
		"[truncated ", "--- harnesses/claude/project/abc/subagents/agent-1.jsonl ---",
	} {
		if !strings.Contains(source.Content, want) {
			t.Errorf("normalized content missing %q", want)
		}
	}
	for _, unwanted := range []string{"SECRET-THINKING", "SIG-", "file-history-snapshot", "tool-results"} {
		if strings.Contains(source.Content, unwanted) {
			t.Errorf("normalized content contains %q", unwanted)
		}
	}
	for _, file := range source.Files {
		if strings.Contains(file, "tool-results") {
			t.Errorf("files include %s", file)
		}
	}
	if source.TextBytes > 16<<10 || source.CapturedBytes < 1<<20 {
		t.Fatalf("text bytes = %d, captured bytes = %d", source.TextBytes, source.CapturedBytes)
	}
	if int64(len(source.Content)) < source.TextBytes {
		t.Fatalf("content length %d below counted text bytes %d", len(source.Content), source.TextBytes)
	}
}

func TestRawGenerationSendsFilesUnchanged(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "contexts"))
	manifest, err := store.Create("state", "state")
	if err != nil {
		t.Fatal(err)
	}
	session := claudeSession(t, 2048)
	writeContextFile(t, manifest.Path, "harnesses/claude/project/abc.jsonl", []byte(session))
	writeContextFile(t, manifest.Path, "harnesses/claude/project/abc/tool-results/r1.txt", []byte("tool output"))
	source, err := store.StateForGeneration("state", GenerationOptions{MaxTextBytes: 1 << 20, Raw: true})
	if err != nil {
		t.Fatal(err)
	}
	if source.InputMode != GenerationInputRaw || !strings.Contains(source.Content, session) || !strings.Contains(source.Content, "tool output") {
		t.Fatalf("raw source = %+v", source)
	}
}

func TestGenerationLimitIgnoresBinaryFiles(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "contexts"))
	manifest, err := store.Create("state", "state")
	if err != nil {
		t.Fatal(err)
	}
	binary := make([]byte, 3<<20)
	for index := range binary {
		binary[index] = 0xff
	}
	writeContextFile(t, manifest.Path, "harnesses/claude/project/image.bin", binary)
	writeContextFile(t, manifest.Path, "harnesses/claude/project/session.jsonl", []byte("small note\n"))
	for _, raw := range []bool{false, true} {
		source, err := store.StateForGeneration("state", GenerationOptions{MaxTextBytes: 1024, Raw: raw})
		if err != nil {
			t.Fatalf("raw=%v: %v", raw, err)
		}
		if len(source.Files) != 1 || source.TextBytes != int64(len("small note\n")) || source.CapturedBytes != source.TextBytes {
			t.Fatalf("raw=%v: source = %+v", raw, source)
		}
	}
}

func TestGenerationLimitErrorReportsSizeAndLargestFiles(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "contexts"))
	manifest, err := store.Create("state", "state")
	if err != nil {
		t.Fatal(err)
	}
	writeContextFile(t, manifest.Path, "harnesses/claude/project/big.jsonl", []byte(strings.Repeat("plain text line\n", 4096)))
	writeContextFile(t, manifest.Path, "harnesses/claude/project/small.jsonl", []byte("note\n"))
	_, err = store.StateForGeneration("state", GenerationOptions{MaxTextBytes: 1024})
	var limit *GenerationLimitError
	if !errors.As(err, &limit) {
		t.Fatalf("error = %v", err)
	}
	if limit.TextBytes != 4096*16+5 || limit.Limit != 1024 || limit.InputMode != GenerationInputNormalized {
		t.Fatalf("limit error = %+v", limit)
	}
	if len(limit.Largest) != 2 || limit.Largest[0].Path != "harnesses/claude/project/big.jsonl" {
		t.Fatalf("largest = %+v", limit.Largest)
	}
	message := err.Error()
	for _, want := range []string{"normalized input for state is 64.0 KiB (65541 bytes)", "limit of 1.0 KiB (1024 bytes)", "largest files:", "harnesses/claude/project/big.jsonl"} {
		if !strings.Contains(message, want) {
			t.Errorf("message %q missing %q", message, want)
		}
	}
}

func TestGenerationSessionSelection(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "contexts"))
	manifest, err := store.Create("state", "state")
	if err != nil {
		t.Fatal(err)
	}
	writeContextFile(t, manifest.Path, "harnesses/claude/project/one.jsonl", []byte("first session\n"))
	writeContextFile(t, manifest.Path, "harnesses/claude/project/one/subagents/agent.jsonl", []byte("first subagent\n"))
	writeContextFile(t, manifest.Path, "harnesses/claude/project/two.jsonl", []byte("second session\n"))
	writeContextFile(t, manifest.Path, "harnesses/codex/sessions/three.jsonl", []byte("third session\n"))
	source, err := store.StateForGeneration("state", GenerationOptions{Sessions: []string{"one", "three"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(source.Content, "first session") || !strings.Contains(source.Content, "first subagent") ||
		!strings.Contains(source.Content, "third session") || strings.Contains(source.Content, "second session") {
		t.Fatalf("content = %s", source.Content)
	}
	if strings.Join(source.Sessions, ",") != "one,three" {
		t.Fatalf("sessions = %v", source.Sessions)
	}
	if _, err := store.StateForGeneration("state", GenerationOptions{Sessions: []string{"missing"}}); err == nil || !strings.Contains(err.Error(), "session missing not found") {
		t.Fatalf("missing session error = %v", err)
	}
}

func TestNormalizeCodexRollout(t *testing.T) {
	big := strings.Repeat("o", 8192)
	rollout := jsonLine(t, map[string]any{"type": "session_meta", "payload": map[string]any{"instructions": big}}) +
		jsonLine(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": "DEVELOPER " + big}}}}) +
		jsonLine(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "fix the build"}}}}) +
		jsonLine(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "reasoning", "encrypted_content": "ENCRYPTED"}}) +
		jsonLine(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call", "name": "shell", "arguments": `{"cmd":"go test"}`}}) +
		jsonLine(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call_output", "output": big}}) +
		jsonLine(t, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "agent_message", "message": "duplicate"}}) +
		jsonLine(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "build fixed"}}}})
	output := string(normalizeForGeneration("harnesses/codex/sessions/s.jsonl", []byte(rollout)))
	for _, want := range []string{"[user] fix the build", `[tool_use shell] {"cmd":"go test"}`, "[tool_result] ", "[truncated ", "[assistant] build fixed"} {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q:\n%s", want, output)
		}
	}
	for _, unwanted := range []string{"DEVELOPER", "ENCRYPTED", "duplicate", "instructions"} {
		if strings.Contains(output, unwanted) {
			t.Errorf("output contains %q", unwanted)
		}
	}
	if len(output) > 2048 {
		t.Fatalf("output is %d bytes", len(output))
	}
}

func TestNormalizeGenericJSONAndUnknownFormats(t *testing.T) {
	export := map[string]any{"messages": []any{map[string]any{
		"info": map[string]any{"role": "assistant"},
		"parts": []any{
			map[string]any{"type": "reasoning", "text": "PRIVATE REASONING"},
			map[string]any{"type": "text", "text": "kept answer"},
			map[string]any{"type": "tool", "state": map[string]any{"output": strings.Repeat("t", 64<<10)}},
		},
	}}}
	data, _ := json.Marshal(export)
	output := string(normalizeForGeneration("harnesses/opencode/sessions/s.json", data))
	if !strings.Contains(output, "kept answer") || strings.Contains(output, "PRIVATE REASONING") || !strings.Contains(output, "[truncated ") || len(output) > 8<<10 {
		t.Fatalf("opencode output (%d bytes) = %.300s", len(output), output)
	}
	if !json.Valid([]byte(output)) {
		t.Fatal("normalized JSON is not valid JSON")
	}
	for _, relative := range []string{"harnesses/claude/project/notes.md", "harnesses/claude/project/plain.jsonl", "memory/MEMORY.md", "harnesses/pi/sessions/bad.json"} {
		input := []byte("not json " + strings.Repeat("z", 10<<10) + "\n")
		if got := normalizeForGeneration(relative, input); string(got) != string(input) {
			t.Errorf("%s changed by normalization", relative)
		}
	}
}

func TestTruncateMiddleKeepsUTF8Valid(t *testing.T) {
	value := strings.Repeat("é", 2000)
	got := truncateMiddle(value, 511)
	if !strings.Contains(got, "[truncated ") || !utf8.ValidString(got) {
		t.Fatalf("truncated = %q", got)
	}
	if short := truncateMiddle("short", 10); short != "short" {
		t.Fatalf("short = %q", short)
	}
}

func TestGenerationSessionIDLayouts(t *testing.T) {
	for relative, want := range map[string]string{
		"harnesses/claude/project/abc.jsonl":                          "abc",
		"harnesses/claude/project/abc/subagents/agent-1.jsonl":        "abc",
		"harnesses/claude/project/abc/tool-results/r1.txt":            "abc",
		"harnesses/codex/sessions/0198-uuid.jsonl":                    "0198-uuid",
		"harnesses/codex/sessions/2026/12/15/rollout-0198-uuid.jsonl": "rollout-0198-uuid",
		"harnesses/opencode/sessions/ses_1.json":                      "ses_1",
		"harnesses/claude/settings.json":                              "",
	} {
		if got := generationSessionID(relative); got != want {
			t.Errorf("generationSessionID(%s) = %q, want %q", relative, got, want)
		}
	}
}

func TestSessionSelectionMatchesCapturedCodexSession(t *testing.T) {
	root := t.TempDir()
	store := New(filepath.Join(root, "contexts"))
	if _, err := store.Create("state", "state"); err != nil {
		t.Fatal(err)
	}
	// Codex writes dated rollout files; capture stores them by session ID.
	rollout := filepath.Join(root, "codex", "sessions", "2026", "12", "15", "rollout-2026-12-15T10-00-00-0198abcd.jsonl")
	line := jsonLine(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "codex session text"}}}})
	writeContextFile(t, filepath.Dir(rollout), filepath.Base(rollout), []byte(line))
	other := filepath.Join(root, "codex", "other.jsonl")
	writeContextFile(t, filepath.Dir(other), filepath.Base(other), []byte(strings.Replace(line, "codex session text", "other session", 1)))
	if _, _, err := store.CaptureSessionFile("state", codexHarness, root, "0198abcd", rollout); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CaptureSessionFile("state", codexHarness, root, "other", other); err != nil {
		t.Fatal(err)
	}
	source, err := store.StateForGeneration("state", GenerationOptions{Sessions: []string{"0198abcd"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(source.Content, "[user] codex session text") || strings.Contains(source.Content, "other session") {
		t.Fatalf("content = %s", source.Content)
	}
}

func TestGenerationInputParameterIsVersioned(t *testing.T) {
	if got := GenerationInputParameter(GenerationInputNormalized); got != "normalized/"+NormalizerVersion {
		t.Fatalf("normalized parameter = %q", got)
	}
	if got := GenerationInputParameter(GenerationInputRaw); got != "raw" {
		t.Fatalf("raw parameter = %q", got)
	}
}
