package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeriveMemoryCreatesProvenancedContextAndIsIdempotent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "contexts")
	t.Setenv("CS_CONTEXT_HOME", home)
	store := localContextStore()
	manifest, err := store.Create("session", "state")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(manifest.Path, "harnesses", "claude", "project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session.jsonl"), []byte("project codename is juniper\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	original := memoryGenerator
	defer func() { memoryGenerator = original }()
	calls := 0
	memoryGenerator = func(_ context.Context, agent, model, prompt string) (string, string, error) {
		calls++
		if agent != "claude" || model != "test" || !strings.Contains(prompt, "codename is juniper") {
			t.Fatalf("unexpected generator input: agent=%s model=%s prompt=%s", agent, model, prompt)
		}
		return "# Project\n\n- Codename: Juniper", "claude/test", nil
	}
	if err := deriveMemory([]string{"session", "--name", "memory", "--model", "test"}); err != nil {
		t.Fatal(err)
	}
	if err := deriveMemory([]string{"session", "--name", "memory", "--model", "test"}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("generator calls = %d, want 1", calls)
	}
	derived, err := store.Get("memory")
	if err != nil {
		t.Fatal(err)
	}
	if derived.Derivation == nil || derived.Derivation.SourceContext != "session" || derived.Derivation.Generator != "claude/test" {
		t.Fatalf("derived manifest = %+v", derived)
	}
}

func TestDeriveMemoryNormalizesInputAndExplainsLimit(t *testing.T) {
	home := filepath.Join(t.TempDir(), "contexts")
	t.Setenv("CS_CONTEXT_HOME", home)
	store := localContextStore()
	manifest, err := store.Create("session", "state")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(manifest.Path, "harnesses", "claude", "project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	result := strings.Repeat("deck text ", 300_000)
	transcript := `{"type":"user","message":{"role":"user","content":"Summarize the decks"}}` + "\n" +
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"` + result + `"}]}}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Launch is Friday."}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "abc.jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	original := memoryGenerator
	defer func() { memoryGenerator = original }()
	memoryGenerator = func(_ context.Context, _, _, prompt string) (string, string, error) {
		if !strings.Contains(prompt, "[assistant] Launch is Friday.") || strings.Contains(prompt, result) {
			t.Fatalf("prompt was not normalized: %.200s", prompt)
		}
		return "# Launch\n\n- Friday", "claude", nil
	}

	err = deriveMemory([]string{"session", "--raw"})
	if err == nil {
		t.Fatal("raw input should exceed the default limit")
	}
	for _, want := range []string{"raw input for session is 2.9 MiB", "over the generation limit of 2.0 MiB (2097152 bytes)", "harnesses/claude/project/abc.jsonl", "drop --raw", "--session ID", "--max-input BYTES", "one generator call"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q:\n%v", want, err)
		}
	}

	if err := deriveMemory([]string{"session", "--name", "memory", "--session", "abc"}); err != nil {
		t.Fatal(err)
	}
	derived, err := store.Get("memory")
	if err != nil {
		t.Fatal(err)
	}
	if parameters := derived.Derivation.Parameters; parameters["input"] != "normalized" || parameters["sessions"] != "abc" {
		t.Fatalf("parameters = %v", parameters)
	}
	if err := deriveMemory([]string{"session", "--name", "memory", "--session", "abc", "--raw", "--max-input", "4000000"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("a different input mode should not reuse the existing memory: %v", err)
	}
}
