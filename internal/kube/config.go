package kube

import (
	"fmt"
	"os"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	// defaultHelperStartTimeout covers a context PVC that binds in 20-35s,
	// as Spectrum Scale does. The upload request is idle while it waits, so
	// the default stays under the 50s idle timeout of IBM Cloud load
	// balancers (and common 60s proxy timeouts): a client gets the retryable
	// storage_not_ready error instead of a dropped connection. Raise it only
	// when every hop in front of Context Service allows a longer idle request.
	defaultHelperStartTimeout = 45 * time.Second
	// maxHelperStartTimeout keeps the wait inside the five-minute upload
	// capability and the helper's 300s ActiveDeadlineSeconds, with time left
	// to stream the bundle.
	maxHelperStartTimeout = 240 * time.Second
)

type Config struct {
	Namespace string
	// ManagedNamespaces are the only namespaces whose Contexts the API
	// serves. Context Service is granted Kubernetes access only there.
	ManagedNamespaces []string
	UploadImage       string
	PodName           string
	RESTConfig        *rest.Config

	// HelperStartTimeout bounds how long an upload or export waits for its
	// helper Pod to run, including binding the context PVC.
	HelperStartTimeout time.Duration
	// HelperServiceAccount names a ServiceAccount, in each context
	// namespace, that helper Pods run as. Empty uses the namespace default.
	HelperServiceAccount string
	// HelperImagePullSecrets name Secrets, in each context namespace, that
	// helper Pods use to pull the Context Service image.
	HelperImagePullSecrets []string
}

func LoadConfig() (Config, error) {
	helper, err := loadHelperConfig(os.Getenv)
	if err != nil {
		return Config{}, err
	}

	restConfig, err := rest.InClusterConfig()
	if err != nil {
		loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
		clientConfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
			loadingRules,
			&clientcmd.ConfigOverrides{},
		)
		restConfig, err = clientConfig.ClientConfig()
		if err != nil {
			return Config{}, err
		}
	}

	helper.Namespace = envOr("CS_NAMESPACE", "context-service")
	helper.ManagedNamespaces, err = parseManagedNamespaces(os.Getenv("CS_MANAGED_NAMESPACES"), helper.Namespace)
	if err != nil {
		return Config{}, err
	}
	helper.UploadImage = os.Getenv("CS_UPLOAD_IMAGE")
	helper.PodName = os.Getenv("POD_NAME")
	helper.RESTConfig = restConfig
	return helper, nil
}

// loadHelperConfig reads the helper Pod settings. Invalid values fail
// startup instead of surfacing later as an upload error.
func loadHelperConfig(getenv func(string) string) (Config, error) {
	config := Config{HelperStartTimeout: defaultHelperStartTimeout}
	if value := strings.TrimSpace(getenv("CS_HELPER_START_TIMEOUT")); value != "" {
		timeout, err := time.ParseDuration(value)
		if err != nil {
			return Config{}, fmt.Errorf("CS_HELPER_START_TIMEOUT: %w", err)
		}
		if timeout <= 0 || timeout > maxHelperStartTimeout {
			return Config{}, fmt.Errorf("CS_HELPER_START_TIMEOUT must be greater than 0 and at most %s, got %s", maxHelperStartTimeout, timeout)
		}
		config.HelperStartTimeout = timeout
	}
	if name := strings.TrimSpace(getenv("CS_HELPER_SERVICE_ACCOUNT")); name != "" {
		if problems := validation.IsDNS1123Subdomain(name); len(problems) > 0 {
			return Config{}, fmt.Errorf("CS_HELPER_SERVICE_ACCOUNT %q: %s", name, strings.Join(problems, "; "))
		}
		config.HelperServiceAccount = name
	}
	for name := range strings.SplitSeq(getenv("CS_HELPER_IMAGE_PULL_SECRETS"), ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if problems := validation.IsDNS1123Subdomain(name); len(problems) > 0 {
			return Config{}, fmt.Errorf("CS_HELPER_IMAGE_PULL_SECRETS %q: %s", name, strings.Join(problems, "; "))
		}
		config.HelperImagePullSecrets = append(config.HelperImagePullSecrets, name)
	}
	return config, nil
}

// parseManagedNamespaces reads a comma-separated namespace list. An empty
// list means only the service's own namespace.
func parseManagedNamespaces(value, fallback string) ([]string, error) {
	var namespaces []string
	seen := map[string]bool{}
	for name := range strings.SplitSeq(value, ",") {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		if problems := validation.IsDNS1123Label(name); len(problems) > 0 {
			return nil, fmt.Errorf("CS_MANAGED_NAMESPACES %q: %s", name, strings.Join(problems, "; "))
		}
		seen[name] = true
		namespaces = append(namespaces, name)
	}
	if len(namespaces) == 0 {
		namespaces = []string{fallback}
	}
	return namespaces, nil
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
