package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossoctl/context-service/internal/contextresource"
)

func TestListStorageClasses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/storage-classes" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"name":"local-path","default":true,"provisioner":"rancher.io/local-path","volumeBindingMode":"WaitForFirstConsumer","reclaimPolicy":"Delete","allowVolumeExpansion":false}]}`))
	}))
	defer server.Close()

	result, err := New(server.URL, "", nil).ListStorageClasses(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result) != 1 || result[0].Name != "local-path" || !result[0].Default {
		t.Fatalf("unexpected storage classes: %+v", result)
	}
}

func TestContextResourcePaths(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		body   string
		call   func(*Client) error
	}{
		{
			name: "list", method: http.MethodGet, path: "/v1/namespaces/team1/contexts",
			body: `{"items":[]}`,
			call: func(c *Client) error {
				_, err := c.ListContexts(context.Background(), "team1")
				return err
			},
		},
		{
			name: "get", method: http.MethodGet, path: "/v1/namespaces/team1/contexts/demo",
			body: `{"name":"demo","namespace":"team1","type":"workspace","status":"ready","storage":{"backend":"pvc","size":"1Gi","accessMode":"ReadWriteOnce"},"attachment":{"kind":"pvc","claimName":"context-demo"}}`,
			call: func(c *Client) error {
				_, err := c.GetContext(context.Background(), "team1", "demo")
				return err
			},
		},
		{
			name: "delete", method: http.MethodDelete, path: "/v1/namespaces/team1/contexts/demo",
			call: func(c *Client) error {
				return c.DeleteContext(context.Background(), "team1", "demo")
			},
		},
		{
			name: "list revisions", method: http.MethodGet, path: "/v1/namespaces/team1/contexts/demo/revisions",
			body: `{"items":[]}`,
			call: func(c *Client) error {
				_, err := c.ListContextRevisions(context.Background(), "team1", "demo")
				return err
			},
		},
		{
			name: "publish revision", method: http.MethodPost, path: "/v1/namespaces/team1/contexts/demo/revisions",
			body: `{"name":"demo","namespace":"team1","currentRevision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","storage":{},"attachment":{}}`,
			call: func(c *Client) error {
				_, err := c.PublishContextRevision(context.Background(), "team1", "demo", contextresource.Revision{
					ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", CreatedAt: time.Now(), Operation: "sync",
				})
				return err
			},
		},
		{
			name: "create snapshot", method: http.MethodPost, path: "/v1/namespaces/team1/contexts/demo/snapshots",
			body: `{"name":"baseline","contextName":"demo","namespace":"team1","status":"creating","snapshotName":"context-demo-baseline","sourceClaimName":"context-demo"}`,
			call: func(c *Client) error {
				_, err := c.CreateContextSnapshot(context.Background(), "team1", "demo", contextresource.SnapshotRequest{Name: "baseline"})
				return err
			},
		},
		{
			name: "list snapshots", method: http.MethodGet, path: "/v1/namespaces/team1/contexts/demo/snapshots",
			body: `{"items":[]}`,
			call: func(c *Client) error {
				_, err := c.ListContextSnapshots(context.Background(), "team1", "demo")
				return err
			},
		},
		{
			name: "clone snapshot", method: http.MethodPost, path: "/v1/namespaces/team1/contexts/demo/clones",
			body: `{"name":"copy","namespace":"team1","storage":{},"attachment":{}}`,
			call: func(c *Client) error {
				_, err := c.CloneContextSnapshot(context.Background(), "team1", "demo", contextresource.CloneRequest{Name: "copy", Snapshot: "baseline"})
				return err
			},
		},
		{
			name: "capabilities", method: http.MethodGet, path: "/v1/namespaces/team1/contexts/demo/capabilities",
			body: `{"snapshots":true,"clones":true,"restore":false}`,
			call: func(c *Client) error {
				_, err := c.ContextLifecycleCapabilities(context.Background(), "team1", "demo")
				return err
			},
		},
		{
			name: "publish query index", method: http.MethodPut, path: "/v1/namespaces/team1/contexts/demo/query-index",
			call: func(c *Client) error {
				return c.PublishContextQueryIndex(context.Background(), "team1", "demo", contextresource.QueryIndex{Revision: strings.Repeat("a", 64)})
			},
		},
		{
			name: "query contexts", method: http.MethodPost, path: "/v1/namespaces/team1/query",
			body: `{"items":[]}`,
			call: func(c *Client) error {
				_, err := c.QueryContexts(context.Background(), "team1", contextresource.QueryRequest{Query: "release"})
				return err
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != test.method || r.URL.Path != test.path {
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				if test.body != "" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(test.body))
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()

			if err := test.call(New(server.URL, "", server.Client())); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not_found","message":"context not found"}`))
	}))
	defer server.Close()

	_, err := New(server.URL, "", nil).GetContext(context.Background(), "team1", "missing")
	if err == nil || err.Error() != "context not found" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestClientSendsContextSubject(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Context-Subject"); got != "agent:researcher" {
			t.Fatalf("subject header = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer server.Close()
	c := New(server.URL, "", server.Client())
	c.SetSubject("agent:researcher")
	if _, err := c.ListContexts(context.Background(), "team1"); err != nil {
		t.Fatal(err)
	}
}

func TestClientSendsToken(t *testing.T) {
	var authorization, legacy string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization, legacy = r.Header.Get("Authorization"), r.Header.Get("X-SH-Auth")
	}))
	defer server.Close()

	jwt := "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJhZGEifQ.c2ln"
	for _, test := range []struct {
		name, token, source, wantAuthorization, wantLegacy string
	}{
		{name: "plain static token", token: "gateway-secret", wantLegacy: "gateway-secret"},
		{name: "static JWT", token: jwt, wantAuthorization: "Bearer " + jwt, wantLegacy: jwt},
		{name: "token source", source: "cached", wantAuthorization: "Bearer cached"},
		{name: "static token wins", token: "gateway-secret", source: "cached", wantLegacy: "gateway-secret"},
		{name: "anonymous"},
	} {
		c := New(server.URL, test.token, nil)
		if test.source != "" {
			source := test.source
			c.SetTokenSource(func(context.Context) (string, error) { return source, nil })
		}
		if err := c.Health(context.Background()); err != nil {
			t.Fatal(err)
		}
		if authorization != test.wantAuthorization || legacy != test.wantLegacy {
			t.Errorf("%s: Authorization = %q, X-SH-Auth = %q", test.name, authorization, legacy)
		}
	}
}

func TestLooksLikeJWT(t *testing.T) {
	for token, want := range map[string]bool{
		"eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJhZGEifQ.c2ln": true,
		"replace-with-gateway-token":                   false,
		"a.b":                                          false,
		"a b.c.d":                                      false,
		".b.c":                                         false,
	} {
		if got := looksLikeJWT(token); got != want {
			t.Errorf("looksLikeJWT(%q) = %v", token, got)
		}
	}
}

func TestWhoAmI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/whoami" || r.Header.Get("Authorization") != "Bearer a.b.c" {
			t.Fatalf("unexpected request: %s %s %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"subject":"user:alice","kind":"user","name":"alice"}`))
	}))
	defer server.Close()
	subject, err := New(server.URL, "a.b.c", nil).WhoAmI(context.Background())
	if err != nil || subject != "user:alice" {
		t.Fatalf("subject = %q, err = %v", subject, err)
	}
}
