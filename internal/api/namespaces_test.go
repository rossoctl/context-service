package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagedNamespacesRejectOtherNamespaces(t *testing.T) {
	manager := &fakeManager{}
	handler := NewHandler(manager, Options{
		ManagedNamespaces: []string{"team1", "team2"}, ControlPlaneToken: "control", Authenticator: testAuthenticator{},
	})
	createBody := func(namespace string) *bytes.Buffer {
		return bytes.NewBufferString(`{"name":"research","namespace":"` + namespace + `","type":"workspace","storage":{"backend":"pvc","size":"1Gi","accessMode":"ReadWriteOnce"}}`)
	}
	tests := []struct {
		name    string
		method  string
		path    string
		body    *bytes.Buffer
		trusted bool
		want    int
	}{
		{name: "list managed", method: http.MethodGet, path: "/v1/namespaces/team2/contexts", want: http.StatusOK},
		{name: "list unmanaged", method: http.MethodGet, path: "/v1/namespaces/kube-system/contexts", want: http.StatusForbidden},
		{name: "get unmanaged", method: http.MethodGet, path: "/v1/namespaces/kube-system/contexts/research", want: http.StatusForbidden},
		{name: "delete unmanaged", method: http.MethodDelete, path: "/v1/namespaces/kube-system/contexts/research", want: http.StatusForbidden},
		{name: "create managed", method: http.MethodPost, path: "/v1/contexts", body: createBody("team1"), want: http.StatusCreated},
		{name: "create unmanaged", method: http.MethodPost, path: "/v1/contexts", body: createBody("kube-system"), want: http.StatusForbidden},
		{name: "storage classes are cluster-wide", method: http.MethodGet, path: "/v1/storage-classes", want: http.StatusOK},
		{name: "trusted delete unmanaged", method: http.MethodDelete, path: "/internal/v1/namespaces/kube-system/contexts/research", trusted: true, want: http.StatusForbidden},
		{name: "upload capability unmanaged", method: http.MethodPost, path: "/v1/namespaces/kube-system/contexts/research/upload-capabilities", trusted: true, want: http.StatusForbidden},
		{name: "trusted create unmanaged", method: http.MethodPost, path: "/internal/v1/contexts", body: createBody("kube-system"), trusted: true, want: http.StatusForbidden},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manager.createdContext.Namespace = ""
			body := test.body
			if body == nil {
				body = &bytes.Buffer{}
			}
			request := httptest.NewRequest(test.method, test.path, body)
			if test.trusted {
				request.Header.Set("Authorization", "Bearer control")
				request.Header.Set("X-Context-Subject", "user:alice")
			} else {
				asSubject(request, "user:alice")
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.want {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.want, response.Body.String())
			}
			if test.want == http.StatusForbidden {
				if !strings.Contains(response.Body.String(), "namespace_not_managed") {
					t.Fatalf("body = %s", response.Body.String())
				}
				if manager.createdContext.Namespace != "" {
					t.Fatalf("manager was called for an unmanaged namespace: %+v", manager.createdContext)
				}
			}
		})
	}
}

// An anonymous caller must not learn which namespaces are managed.
func TestManagedNamespacesAuthenticateFirst(t *testing.T) {
	handler := NewHandler(&fakeManager{}, Options{ManagedNamespaces: []string{"team1"}, Authenticator: testAuthenticator{}})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/namespaces/kube-system/contexts", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401: %s", response.Code, response.Body.String())
	}
}

func TestNoManagedNamespacesAllowsAll(t *testing.T) {
	response := httptest.NewRecorder()
	newTestHandler(&fakeManager{}).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/namespaces/anything/contexts", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d", response.Code)
	}
}
