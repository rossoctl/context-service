package kube

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rossoctl/context-service/internal/contextresource"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func envMap(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestLoadHelperConfigDefaults(t *testing.T) {
	config, err := loadHelperConfig(envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	if config.HelperStartTimeout != defaultHelperStartTimeout || config.HelperServiceAccount != "" || len(config.HelperImagePullSecrets) != 0 {
		t.Fatalf("defaults = %+v", config)
	}
}

func TestLoadHelperConfigReadsSettings(t *testing.T) {
	config, err := loadHelperConfig(envMap(map[string]string{
		"CS_HELPER_START_TIMEOUT":      "2m",
		"CS_HELPER_SERVICE_ACCOUNT":    "context-helper",
		"CS_HELPER_IMAGE_PULL_SECRETS": " registry-a, ,registry-b ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if config.HelperStartTimeout != 2*time.Minute || config.HelperServiceAccount != "context-helper" {
		t.Fatalf("config = %+v", config)
	}
	if strings.Join(config.HelperImagePullSecrets, ",") != "registry-a,registry-b" {
		t.Fatalf("pull secrets = %q", config.HelperImagePullSecrets)
	}
}

func TestLoadHelperConfigRejectsInvalidSettings(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"unparsable timeout": {"CS_HELPER_START_TIMEOUT": "soon"},
		"zero timeout":       {"CS_HELPER_START_TIMEOUT": "0s"},
		"timeout too long":   {"CS_HELPER_START_TIMEOUT": "5m"},
		"bad account":        {"CS_HELPER_SERVICE_ACCOUNT": "Not_Valid"},
		"bad secret":         {"CS_HELPER_IMAGE_PULL_SECRETS": "ok,Bad Secret"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadHelperConfig(envMap(env)); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestBuildContextUploadPodUsesHelperCredentials(t *testing.T) {
	helper := helperPodSettings{
		Image:            "registry.example.com/context-service@sha256:" + strings.Repeat("a", 64),
		ServiceAccount:   "context-helper",
		ImagePullSecrets: []string{"registry-a", "registry-b"},
	}
	for _, pod := range []*corev1.Pod{
		buildContextUploadPod("team1", "context-research", types.UID("uid"), helper),
		buildContextExportPod("team1", "context-research", types.UID("uid"), helper),
	} {
		if pod.Spec.Containers[0].Image != helper.Image {
			t.Fatalf("image = %q, want the digest-pinned image", pod.Spec.Containers[0].Image)
		}
		if pod.Spec.ServiceAccountName != "context-helper" {
			t.Fatalf("service account = %q", pod.Spec.ServiceAccountName)
		}
		if len(pod.Spec.ImagePullSecrets) != 2 || pod.Spec.ImagePullSecrets[0].Name != "registry-a" || pod.Spec.ImagePullSecrets[1].Name != "registry-b" {
			t.Fatalf("image pull secrets = %#v", pod.Spec.ImagePullSecrets)
		}
		if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
			t.Fatal("a named helper ServiceAccount must still not mount a token")
		}
	}
}

func TestBuildContextUploadPodDefaultsToNoCredentials(t *testing.T) {
	pod := buildContextUploadPod("team1", "context-research", types.UID("uid"), helperPodSettings{Image: "context-service:test"})
	if pod.Spec.ServiceAccountName != "" || pod.Spec.ImagePullSecrets != nil {
		t.Fatalf("public-registry default changed: account=%q secrets=%#v", pod.Spec.ServiceAccountName, pod.Spec.ImagePullSecrets)
	}
}

func helperTestPod(mutate func(*corev1.Pod)) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "context-upload-x", Namespace: "team1"},
		Status:     corev1.PodStatus{Phase: corev1.PodPending},
	}
	if mutate != nil {
		mutate(pod)
	}
	return pod
}

func waitingStatus(reason, message string) []corev1.ContainerStatus {
	return []corev1.ContainerStatus{{Name: "uploader", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: message}}}}
}

func TestDescribeHelperPod(t *testing.T) {
	class := "scale-fileset"
	pending := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "context-research"},
		Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &class},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
	}
	bound := pending.DeepCopy()
	bound.Status.Phase = corev1.ClaimBound
	unscheduled := helperTestPod(func(pod *corev1.Pod) {
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/3 nodes are available: insufficient memory"}}
	})
	tests := []struct {
		name string
		pvc  *corev1.PersistentVolumeClaim
		pod  *corev1.Pod
		want []string
	}{
		{name: "pending PVC wins over scheduling", pvc: pending, pod: unscheduled, want: []string{"context PVC context-research is still Pending", "storage class scale-fileset", "CS_HELPER_START_TIMEOUT"}},
		{name: "unschedulable", pvc: bound, pod: unscheduled, want: []string{"not scheduled", "insufficient memory"}},
		{name: "image pull", pvc: bound, pod: helperTestPod(func(pod *corev1.Pod) {
			pod.Status.ContainerStatuses = waitingStatus("ErrImagePull", "401 Unauthorized")
		}), want: []string{"ErrImagePull", "401 Unauthorized", "namespace team1", "CS_HELPER_IMAGE_PULL_SECRETS"}},
		{name: "container config", pvc: bound, pod: helperTestPod(func(pod *corev1.Pod) {
			pod.Status.ContainerStatuses = waitingStatus("CreateContainerConfigError", "bad config")
		}), want: []string{"CreateContainerConfigError", "bad config"}},
		{name: "failed", pvc: bound, pod: helperTestPod(func(pod *corev1.Pod) {
			pod.Status.Phase = corev1.PodFailed
			pod.Status.Reason = "DeadlineExceeded"
		}), want: []string{"phase Failed", "DeadlineExceeded"}},
		{name: "creating", pvc: bound, pod: helperTestPod(func(pod *corev1.Pod) {
			pod.Status.ContainerStatuses = waitingStatus("ContainerCreating", "")
		}), want: []string{"helper Pod is Pending"}},
		{name: "unknown pod", want: []string{"unavailable"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := describeHelperPod(test.pvc, test.pod)
			for _, want := range test.want {
				if !strings.Contains(got, want) {
					t.Fatalf("describeHelperPod = %q, want it to contain %q", got, want)
				}
			}
		})
	}
	if got := describeHelperPod(bound, helperTestPod(func(pod *corev1.Pod) {
		pod.Status.ContainerStatuses = waitingStatus("CreateContainerConfigError", "")
	})); strings.Contains(got, "PULL_SECRETS") {
		t.Fatalf("non-pull failures must not suggest pull secrets: %q", got)
	}
}

func TestWaitForContextHelperPodFailsFastOnImagePullBackOff(t *testing.T) {
	pod := helperTestPod(func(pod *corev1.Pod) {
		pod.Status.ContainerStatuses = waitingStatus("ImagePullBackOff", `Back-off pulling image "registry.example.com/context-service@sha256:abc"`)
	})
	manager := &Manager{core: kubernetesfake.NewSimpleClientset(pod), config: Config{HelperStartTimeout: time.Minute}}
	started := time.Now()
	err := manager.waitForContextHelperPod(context.Background(), "team1", pod.Name, "context-research")
	if err == nil || errors.Is(err, contextresource.ErrStorageNotReady) || !strings.Contains(err.Error(), "ImagePullBackOff") || !strings.Contains(err.Error(), "CS_HELPER_IMAGE_PULL_SECRETS") {
		t.Fatalf("error = %v", err)
	}
	if time.Since(started) > 10*time.Second {
		t.Fatalf("image pull failure took %s, want an immediate error", time.Since(started))
	}
}

func TestWaitForContextHelperPodReportsPendingPVCOnTimeout(t *testing.T) {
	pvc := uploadTestPVC("pvc-uid", "", "")
	pvc.Status.Phase = corev1.ClaimPending
	pod := helperTestPod(nil)
	manager := &Manager{core: kubernetesfake.NewSimpleClientset(pvc, pod), config: Config{HelperStartTimeout: time.Second}}
	err := manager.waitForContextHelperPod(context.Background(), "team1", pod.Name, pvc.Name)
	if err == nil || !strings.Contains(err.Error(), "did not start within 1s") || !strings.Contains(err.Error(), "still Pending") {
		t.Fatalf("error = %v", err)
	}
	if !errors.Is(err, contextresource.ErrStorageNotReady) {
		t.Fatalf("a Pending PVC must read as storage not ready: %v", err)
	}
}

func TestWaitForContextHelperPodReportsUnscheduledAsStorageNotReady(t *testing.T) {
	pvc := uploadTestPVC("pvc-uid", "", "")
	pvc.Status.Phase = corev1.ClaimBound
	pod := helperTestPod(func(pod *corev1.Pod) {
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "pod has unbound immediate PersistentVolumeClaims"}}
	})
	manager := &Manager{core: kubernetesfake.NewSimpleClientset(pvc, pod), config: Config{HelperStartTimeout: time.Second}}
	err := manager.waitForContextHelperPod(context.Background(), "team1", pod.Name, pvc.Name)
	if !errors.Is(err, contextresource.ErrStorageNotReady) || !strings.Contains(err.Error(), "unbound immediate PersistentVolumeClaims") {
		t.Fatalf("error = %v", err)
	}
}

func TestWaitForContextHelperPodTimeoutWithoutStorageCauseIsNotStorageNotReady(t *testing.T) {
	pvc := uploadTestPVC("pvc-uid", "", "")
	pvc.Status.Phase = corev1.ClaimBound
	pod := helperTestPod(func(pod *corev1.Pod) {
		pod.Status.ContainerStatuses = waitingStatus("ErrImagePull", "registry unavailable")
	})
	manager := &Manager{core: kubernetesfake.NewSimpleClientset(pvc, pod), config: Config{HelperStartTimeout: time.Second}}
	err := manager.waitForContextHelperPod(context.Background(), "team1", pod.Name, pvc.Name)
	if err == nil || errors.Is(err, contextresource.ErrStorageNotReady) || !strings.Contains(err.Error(), "ErrImagePull") {
		t.Fatalf("error = %v", err)
	}
}

func TestWaitForContextHelperPodReturnsWhenRunning(t *testing.T) {
	pod := helperTestPod(func(pod *corev1.Pod) { pod.Status.Phase = corev1.PodRunning })
	manager := &Manager{core: kubernetesfake.NewSimpleClientset(pod), config: Config{HelperStartTimeout: time.Second}}
	if err := manager.waitForContextHelperPod(context.Background(), "team1", pod.Name, "context-research"); err != nil {
		t.Fatal(err)
	}
}

func TestWaitForContextHelperPodHonorsCancellation(t *testing.T) {
	pod := helperTestPod(nil)
	manager := &Manager{core: kubernetesfake.NewSimpleClientset(pod), config: Config{HelperStartTimeout: time.Minute}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := manager.waitForContextHelperPod(ctx, "team1", pod.Name, "context-research")
	if err == nil || errors.Is(err, contextresource.ErrStorageNotReady) || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("error = %v", err)
	}
}

func TestWaitForContextHelperPodRetriesTransientErrors(t *testing.T) {
	pod := helperTestPod(nil)
	client := kubernetesfake.NewSimpleClientset(pod)
	calls := 0
	client.PrependReactor("get", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		if calls == 1 {
			return true, nil, errors.New("connection reset")
		}
		running := pod.DeepCopy()
		running.Status.Phase = corev1.PodRunning
		return true, running, nil
	})
	manager := &Manager{core: client, config: Config{HelperStartTimeout: 5 * time.Second}}
	if err := manager.waitForContextHelperPod(context.Background(), "team1", pod.Name, "context-research"); err != nil {
		t.Fatal(err)
	}
}

func TestWaitForContextHelperPodStopsWhenPodIsDeleted(t *testing.T) {
	manager := &Manager{core: kubernetesfake.NewSimpleClientset(), config: Config{HelperStartTimeout: time.Minute}}
	err := manager.waitForContextHelperPod(context.Background(), "team1", "gone", "context-research")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error = %v", err)
	}
}

func TestParseManagedNamespaces(t *testing.T) {
	got, err := parseManagedNamespaces(" team1, team2 ,team1,", "context-service")
	if err != nil || strings.Join(got, ",") != "team1,team2" {
		t.Fatalf("namespaces = %q, error = %v", got, err)
	}
	got, err = parseManagedNamespaces("", "context-service")
	if err != nil || strings.Join(got, ",") != "context-service" {
		t.Fatalf("default namespaces = %q, error = %v", got, err)
	}
	if _, err := parseManagedNamespaces("team1,Team_2", "context-service"); err == nil {
		t.Fatal("expected an invalid namespace error")
	}
}
