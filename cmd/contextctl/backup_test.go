package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rossoctl/context-service/internal/client"
	"github.com/rossoctl/context-service/internal/contextbackup"
)

func TestBackupAttemptSkipsUnchangedRevisionAndRetriesFailure(t *testing.T) {
	home := filepath.Join(t.TempDir(), "contexts")
	t.Setenv("CS_CONTEXT_HOME", home)
	store := localContextStore()
	manifest, err := store.Create("demo", "state")
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(manifest.Path, "harnesses", "claude", "project")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(stateDir, "session.jsonl")
	if err := os.WriteFile(stateFile, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	original := backupPush
	defer func() { backupPush = original }()
	pushes := 0
	backupPush = func(context.Context, *client.Client, string, string) error {
		pushes++
		return nil
	}
	config := contextbackup.NewConfig("s3://contexts/demo", time.Minute, time.Second)
	status := backupAttempt(context.Background(), nil, store, "demo", config, contextbackup.Status{})
	if pushes != 1 || status.SourceRevision == "" || status.LastSuccess.IsZero() {
		t.Fatalf("first backup: pushes=%d status=%+v", pushes, status)
	}
	status = backupAttempt(context.Background(), nil, store, "demo", config, status)
	if pushes != 1 {
		t.Fatalf("unchanged context was uploaded again: pushes=%d", pushes)
	}

	if err := os.WriteFile(stateFile, []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backupPush = func(context.Context, *client.Client, string, string) error {
		pushes++
		return errors.New("temporary failure")
	}
	failed := backupAttempt(context.Background(), nil, store, "demo", config, status)
	if pushes != 2 || failed.ConsecutiveFailures != 1 || failed.LastError == "" || failed.SourceRevision != status.SourceRevision {
		t.Fatalf("failed backup: pushes=%d status=%+v", pushes, failed)
	}
	backupPush = func(context.Context, *client.Client, string, string) error {
		pushes++
		return nil
	}
	retried := backupAttempt(context.Background(), nil, store, "demo", config, failed)
	if pushes != 3 || retried.ConsecutiveFailures != 0 || retried.LastError != "" || retried.SourceRevision == status.SourceRevision {
		t.Fatalf("retried backup: pushes=%d status=%+v", pushes, retried)
	}
}

func TestBackupAttemptPushesWhenTargetChanges(t *testing.T) {
	home := filepath.Join(t.TempDir(), "contexts")
	t.Setenv("CS_CONTEXT_HOME", home)
	store := localContextStore()
	manifest, err := store.Create("demo", "state")
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(manifest.Path, "harnesses", "claude", "project")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "session.jsonl"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	original := backupPush
	defer func() { backupPush = original }()
	var pushedTo []string
	backupPush = func(_ context.Context, _ *client.Client, _ string, target string) error {
		pushedTo = append(pushedTo, target)
		return nil
	}
	s3 := contextbackup.NewConfig("s3://contexts/demo", time.Minute, time.Second)
	status := backupAttempt(context.Background(), nil, store, "demo", s3, contextbackup.Status{})
	if len(pushedTo) != 1 || status.Target != s3.Target {
		t.Fatalf("first backup: pushed=%v status=%+v", pushedTo, status)
	}

	pvc := contextbackup.NewConfig("pvc://context-service/demo-cloud", time.Minute, time.Second)
	switched := backupAttempt(context.Background(), nil, store, "demo", pvc, status)
	if len(pushedTo) != 2 || pushedTo[1] != pvc.Target {
		t.Fatalf("new target got no push for an unchanged revision: pushed=%v", pushedTo)
	}
	if switched.Target != pvc.Target || switched.SourceRevision != status.SourceRevision || switched.LastSuccess.IsZero() || switched.LastAttempt.IsZero() {
		t.Fatalf("status after switch: %+v", switched)
	}
	backupAttempt(context.Background(), nil, store, "demo", pvc, switched)
	if len(pushedTo) != 2 {
		t.Fatalf("unchanged context was uploaded again to the same target: pushed=%v", pushedTo)
	}
}

func TestBackupAttemptRetriesFailedFirstPushToNewTarget(t *testing.T) {
	home := filepath.Join(t.TempDir(), "contexts")
	t.Setenv("CS_CONTEXT_HOME", home)
	store := localContextStore()
	manifest, err := store.Create("demo", "state")
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(manifest.Path, "harnesses", "claude", "project")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "session.jsonl"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	original := backupPush
	defer func() { backupPush = original }()
	pushes := 0
	fail := false
	backupPush = func(context.Context, *client.Client, string, string) error {
		pushes++
		if fail {
			return errors.New("PVC not bound yet")
		}
		return nil
	}
	s3 := contextbackup.NewConfig("s3://contexts/demo", time.Minute, time.Second)
	status := backupAttempt(context.Background(), nil, store, "demo", s3, contextbackup.Status{})

	pvc := contextbackup.NewConfig("pvc://context-service/demo-cloud", time.Minute, time.Second)
	fail = true
	failed := backupAttempt(context.Background(), nil, store, "demo", pvc, status)
	if pushes != 2 || failed.LastError == "" || failed.SourceRevision != "" || !failed.LastSuccess.IsZero() {
		t.Fatalf("failed first push to new target: pushes=%d status=%+v", pushes, failed)
	}
	fail = false
	retried := backupAttempt(context.Background(), nil, store, "demo", pvc, failed)
	if pushes != 3 || retried.LastError != "" || retried.SourceRevision != status.SourceRevision || retried.Target != pvc.Target {
		t.Fatalf("retry after failed first push: pushes=%d status=%+v", pushes, retried)
	}
}

func TestStatusForTargetDropsOtherTargetsResults(t *testing.T) {
	old := contextbackup.Status{
		PID: 42, Running: true, Target: "s3://contexts/demo",
		LastAttempt: time.Now(), LastSuccess: time.Now(), SourceRevision: "abc", Files: 3, Bytes: 10,
		LastError: "boom", ConsecutiveFailures: 2,
	}
	same := statusForTarget(old, "s3://contexts/demo")
	if same != old {
		t.Fatalf("same target changed status: %+v", same)
	}
	moved := statusForTarget(old, "pvc://context-service/demo-cloud")
	want := contextbackup.Status{PID: 42, Running: true, Target: "pvc://context-service/demo-cloud"}
	if moved != want {
		t.Fatalf("new target kept old results: %+v", moved)
	}
}

func TestBackupTargetValidationAndRetryBounds(t *testing.T) {
	for _, target := range []string{"s3://contexts/demo", "pvc://agents/cloud-demo"} {
		if err := validateBackupTarget(target); err != nil {
			t.Errorf("valid target %q: %v", target, err)
		}
	}
	for _, target := range []string{"", "contexts/demo", "pvc://agents", "pvc:///demo"} {
		if err := validateBackupTarget(target); err == nil {
			t.Errorf("accepted invalid target %q", target)
		}
	}
	if got := retryDelay(1, 10*time.Minute); got != 5*time.Second {
		t.Fatalf("first retry = %s", got)
	}
	if got := retryDelay(99, 10*time.Minute); got != time.Minute {
		t.Fatalf("bounded retry = %s", got)
	}
	if got := retryDelay(3, 7*time.Second); got != 7*time.Second {
		t.Fatalf("short interval retry = %s", got)
	}
}
