package kube

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rossoctl/context-service/internal/contextresource"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
)

// helperPodSettings are the deployment-wide settings every upload and export
// helper Pod shares.
type helperPodSettings struct {
	Image            string
	ServiceAccount   string
	ImagePullSecrets []string
}

func (m *Manager) helperPodSettings() helperPodSettings {
	return helperPodSettings{
		Image:            m.config.UploadImage,
		ServiceAccount:   m.config.HelperServiceAccount,
		ImagePullSecrets: m.config.HelperImagePullSecrets,
	}
}

func (m *Manager) helperStartTimeout() time.Duration {
	if m.config.HelperStartTimeout > 0 {
		return m.config.HelperStartTimeout
	}
	return defaultHelperStartTimeout
}

// Waiting reasons that will not clear on their own while the helper waits.
// ErrImagePull is left out: the kubelet retries it once before it reports
// ImagePullBackOff, and a transient registry error can still recover.
var fatalHelperWaitingReasons = map[string]bool{
	"ImagePullBackOff":           true,
	"ErrImageNeverPull":          true,
	"InvalidImageName":           true,
	"CreateContainerConfigError": true,
	"RunContainerError":          true,
}

var imagePullReasons = map[string]bool{
	"ErrImagePull":      true,
	"ImagePullBackOff":  true,
	"ErrImageNeverPull": true,
	"InvalidImageName":  true,
}

const helperPollInterval = 500 * time.Millisecond

// waitForContextHelperPod waits until the helper Pod runs. It fails at once
// on a container error that cannot recover, and on timeout it reports what
// held the Pod back: a Pending context PVC, scheduling, or the container.
// A timeout caused by a Pending PVC or an unscheduled Pod wraps
// contextresource.ErrStorageNotReady so the caller can retry.
func (m *Manager) waitForContextHelperPod(ctx context.Context, namespace, podName, claimName string) error {
	timeout := m.helperStartTimeout()
	var last *corev1.Pod
	err := wait.PollUntilContextTimeout(ctx, helperPollInterval, timeout, true, func(ctx context.Context) (bool, error) {
		pod, err := m.core.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, err
		}
		if err != nil {
			// Retry transient API errors. Near the deadline the client rate
			// limiter also fails here; that must still read as a timeout.
			return false, nil
		}
		last = pod
		switch pod.Status.Phase {
		case corev1.PodRunning:
			return true, nil
		case corev1.PodFailed, corev1.PodSucceeded:
			return false, errors.New(describeHelperPod(nil, pod))
		}
		if container, waiting := helperWaitingContainer(pod); waiting != nil && fatalHelperWaitingReasons[waiting.Reason] {
			return false, errors.New(describeHelperWaiting(pod, container, waiting))
		}
		return false, nil
	})
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("wait for context helper: %w", ctx.Err())
	}
	if !wait.Interrupted(err) {
		return fmt.Errorf("context helper failed to start: %w", err)
	}
	// The poll context has expired; read the PVC with a fresh, short one.
	lookupContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pvc, err := m.core.CoreV1().PersistentVolumeClaims(namespace).Get(lookupContext, claimName, metav1.GetOptions{})
	if err != nil {
		pvc = nil
	}
	if helperBlockedOnStorage(pvc, last) {
		return fmt.Errorf("%w: context helper did not start within %s: %s", contextresource.ErrStorageNotReady, timeout, describeHelperPod(pvc, last))
	}
	return fmt.Errorf("context helper did not start within %s: %s", timeout, describeHelperPod(pvc, last))
}

// helperBlockedOnStorage reports whether the cause describeHelperPod names
// is the context PVC still binding or the Pod not yet scheduled. Both can
// clear on their own, so a retry may succeed; a WaitForFirstConsumer PVC
// keeps provisioning after the helper Pod is deleted.
func helperBlockedOnStorage(pvc *corev1.PersistentVolumeClaim, pod *corev1.Pod) bool {
	if pvc != nil && pvc.Status.Phase == corev1.ClaimPending {
		return true
	}
	if pod == nil || pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
		return false
	}
	if _, waiting := helperWaitingContainer(pod); waiting != nil {
		return false
	}
	return helperUnscheduled(pod) != nil
}

func helperUnscheduled(pod *corev1.Pod) *corev1.PodCondition {
	for i, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
			return &pod.Status.Conditions[i]
		}
	}
	return nil
}

// describeHelperPod explains why a helper Pod is not running, most specific
// cause first. pvc and pod may be nil when they could not be read.
func describeHelperPod(pvc *corev1.PersistentVolumeClaim, pod *corev1.Pod) string {
	if pvc != nil && pvc.Status.Phase == corev1.ClaimPending {
		class := "the default storage class"
		if pvc.Spec.StorageClassName != nil && *pvc.Spec.StorageClassName != "" {
			class = "storage class " + *pvc.Spec.StorageClassName
		}
		return fmt.Sprintf("context PVC %s is still Pending: %s has not bound a volume yet; retry, or if this storage always binds slowly, raise CS_HELPER_START_TIMEOUT (keep it under the idle timeout of any load balancer in front of Context Service)", pvc.Name, class)
	}
	if pod == nil {
		return "helper Pod status is unavailable"
	}
	if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
		detail := pod.Status.Reason
		if pod.Status.Message != "" {
			detail = strings.TrimSpace(detail + " " + pod.Status.Message)
		}
		for _, status := range pod.Status.ContainerStatuses {
			if terminated := status.State.Terminated; terminated != nil {
				detail = strings.TrimSpace(fmt.Sprintf("%s container %s exited %d (%s) %s", detail, status.Name, terminated.ExitCode, terminated.Reason, terminated.Message))
			}
		}
		if detail == "" {
			return fmt.Sprintf("helper Pod entered phase %s", pod.Status.Phase)
		}
		return fmt.Sprintf("helper Pod entered phase %s: %s", pod.Status.Phase, detail)
	}
	if container, waiting := helperWaitingContainer(pod); waiting != nil {
		return describeHelperWaiting(pod, container, waiting)
	}
	if condition := helperUnscheduled(pod); condition != nil {
		return fmt.Sprintf("helper Pod is not scheduled: %s: %s", condition.Reason, condition.Message)
	}
	return fmt.Sprintf("helper Pod is %s", podPhase(pod))
}

func describeHelperWaiting(pod *corev1.Pod, container string, waiting *corev1.ContainerStateWaiting) string {
	message := fmt.Sprintf("helper container %s is waiting: %s", container, waiting.Reason)
	if waiting.Message != "" {
		message += ": " + waiting.Message
	}
	if imagePullReasons[waiting.Reason] {
		message += fmt.Sprintf("; if the Context Service image is in a private registry, create a pull Secret in namespace %s and set CS_HELPER_IMAGE_PULL_SECRETS or CS_HELPER_SERVICE_ACCOUNT", pod.Namespace)
	}
	return message
}

// helperWaitingContainer returns the first container that reports a waiting
// reason other than the normal ContainerCreating.
func helperWaitingContainer(pod *corev1.Pod) (string, *corev1.ContainerStateWaiting) {
	statuses := append(append([]corev1.ContainerStatus{}, pod.Status.InitContainerStatuses...), pod.Status.ContainerStatuses...)
	for _, status := range statuses {
		if waiting := status.State.Waiting; waiting != nil && waiting.Reason != "" && waiting.Reason != "ContainerCreating" && waiting.Reason != "PodInitializing" {
			return status.Name, waiting
		}
	}
	return "", nil
}

func podPhase(pod *corev1.Pod) corev1.PodPhase {
	if pod.Status.Phase == "" {
		return corev1.PodPending
	}
	return pod.Status.Phase
}
