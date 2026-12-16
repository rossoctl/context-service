package api

import (
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/rossoctl/context-service/internal/contextresource"
	"github.com/rossoctl/context-service/internal/storageclass"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
)

const ReadHeaderTimeout = 5 * time.Second

var poolNamePattern = regexp.MustCompile(`^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$`)

type handler struct {
	manager interface {
		contextresource.Manager
		storageclass.Manager
	}
	uploads *uploadCapabilities
	signer  *uploadSigner
	auth    Authenticator
}

type Options struct {
	ControlPlaneToken string
	// Authenticator verifies public /v1 callers. Nil rejects every public call that does not
	// carry the control-plane token.
	Authenticator Authenticator
	// UploadSigningKey signs upload tokens (ES256). Nil means a key generated at
	// startup, which a gateway caching the JWKS will not know after a restart.
	UploadSigningKey *ecdsa.PrivateKey
}

func NewHandler(manager interface {
	contextresource.Manager
	storageclass.Manager
}, options ...Options) http.Handler {
	var configured Options
	if len(options) > 0 {
		configured = options[0]
	}
	signer, err := newUploadSigner(configured.UploadSigningKey)
	if err != nil {
		panic(fmt.Sprintf("create upload signing key: %v", err))
	}
	h := &handler{manager: manager, uploads: newUploadCapabilities(strings.TrimSpace(configured.ControlPlaneToken)), signer: signer, auth: configured.Authenticator}
	if h.auth == nil {
		h.auth = (*TokenAuthenticator)(nil)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.health)
	mux.HandleFunc("GET /.well-known/jwks.json", h.uploadJWKS)
	mux.HandleFunc("POST /v1/contexts", h.authenticated(h.createContext))
	mux.HandleFunc("POST /internal/v1/contexts", h.createTrustedContext)
	mux.HandleFunc("DELETE /internal/v1/namespaces/{namespace}/contexts/{name}", h.deleteTrustedContext)
	mux.HandleFunc("GET /v1/whoami", h.authenticated(h.whoami))
	mux.HandleFunc("GET /v1/storage-classes", h.authenticated(h.listStorageClasses))
	mux.HandleFunc("GET /v1/namespaces/{namespace}/contexts", h.authenticated(h.listContexts))
	mux.HandleFunc("GET /v1/namespaces/{namespace}/contexts/{name}", h.authenticated(h.getContext))
	mux.HandleFunc("POST /v1/namespaces/{namespace}/contexts/{name}/upload-capabilities", h.issueContextUpload)
	mux.HandleFunc("PUT /v1/uploads/{id}", h.uploadContext)
	mux.HandleFunc("POST /internal/v1/namespaces/{namespace}/contexts/{name}/freeze", h.freezeContext)
	mux.HandleFunc("GET /internal/v1/namespaces/{namespace}/contexts/{name}/revisions/{revision}/bundle", h.exportFrozenContext)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/contexts/{name}/revisions", h.authenticated(h.listContextRevisions))
	mux.HandleFunc("POST /v1/namespaces/{namespace}/contexts/{name}/revisions", h.authenticated(h.publishContextRevision))
	mux.HandleFunc("POST /v1/namespaces/{namespace}/contexts/{name}/snapshots", h.authenticated(h.createContextSnapshot))
	mux.HandleFunc("GET /v1/namespaces/{namespace}/contexts/{name}/snapshots", h.authenticated(h.listContextSnapshots))
	mux.HandleFunc("GET /v1/namespaces/{namespace}/contexts/{name}/snapshots/{snapshot}", h.authenticated(h.getContextSnapshot))
	mux.HandleFunc("POST /v1/namespaces/{namespace}/contexts/{name}/clones", h.authenticated(h.cloneContextSnapshot))
	mux.HandleFunc("POST /v1/namespaces/{namespace}/contexts/{name}/restore", h.authenticated(h.restoreContextSnapshot))
	mux.HandleFunc("PUT /v1/namespaces/{namespace}/contexts/{name}/retention", h.authenticated(h.setContextRetention))
	mux.HandleFunc("POST /v1/namespaces/{namespace}/contexts/{name}/gc", h.authenticated(h.garbageCollectContextSnapshots))
	mux.HandleFunc("GET /v1/namespaces/{namespace}/contexts/{name}/capabilities", h.authenticated(h.contextLifecycleCapabilities))
	mux.HandleFunc("PUT /v1/namespaces/{namespace}/contexts/{name}/query-index", h.authenticated(h.publishContextQueryIndex))
	mux.HandleFunc("POST /v1/namespaces/{namespace}/query", h.authenticated(h.queryContexts))
	mux.HandleFunc("GET /v1/namespaces/{namespace}/contexts/{name}/grants", h.authenticated(h.listContextGrants))
	mux.HandleFunc("PUT /v1/namespaces/{namespace}/contexts/{name}/grants", h.authenticated(h.setContextGrant))
	mux.HandleFunc("DELETE /v1/namespaces/{namespace}/contexts/{name}/grants", h.authenticated(h.revokeContextGrant))
	mux.HandleFunc("GET /v1/namespaces/{namespace}/contexts/{name}/consumers", h.authenticated(h.listContextConsumers))
	mux.HandleFunc("PUT /v1/namespaces/{namespace}/contexts/{name}/consumers", h.authenticated(h.attachContextConsumer))
	mux.HandleFunc("DELETE /v1/namespaces/{namespace}/contexts/{name}/consumers", h.authenticated(h.detachContextConsumer))
	mux.HandleFunc("GET /v1/namespaces/{namespace}/contexts/{name}/audit", h.authenticated(h.listContextAudit))
	mux.HandleFunc("DELETE /v1/namespaces/{namespace}/contexts/{name}", h.authenticated(h.deleteContext))
	return mux
}

func (h *handler) publishContextQueryIndex(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionWrite) {
		return
	}
	var index contextresource.QueryIndex
	if err := decodeBody(w, r, &index); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := h.manager.PublishContextQueryIndex(r.Context(), r.PathValue("namespace"), r.PathValue("name"), index); err != nil {
		writeContextError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) queryContexts(w http.ResponseWriter, r *http.Request) {
	var request contextresource.QueryRequest
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	result, err := h.manager.QueryContexts(r.Context(), r.PathValue("namespace"), requestSubject(r), request)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *handler) createContextSnapshot(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionWrite) {
		return
	}
	var request contextresource.SnapshotRequest
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateResourceName("snapshot", request.Name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	result, err := h.manager.CreateContextSnapshot(r.Context(), r.PathValue("namespace"), r.PathValue("name"), request)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (h *handler) listContextSnapshots(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionRead) {
		return
	}
	items, err := h.manager.ListContextSnapshots(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, contextresource.SnapshotList{Items: items})
}

func (h *handler) getContextSnapshot(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionRead) {
		return
	}
	result, err := h.manager.GetContextSnapshot(r.Context(), r.PathValue("namespace"), r.PathValue("name"), r.PathValue("snapshot"))
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *handler) cloneContextSnapshot(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionDerive) {
		return
	}
	var request contextresource.CloneRequest
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateResourceName("name", request.Name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateResourceName("snapshot", request.Snapshot); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	request.Owner = requestSubject(r)
	result, err := h.manager.CloneContextSnapshot(r.Context(), r.PathValue("namespace"), r.PathValue("name"), request)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (h *handler) restoreContextSnapshot(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionWrite) {
		return
	}
	var request contextresource.RestoreRequest
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateResourceName("snapshot", request.Snapshot); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	result, err := h.manager.RestoreContextSnapshot(r.Context(), r.PathValue("namespace"), r.PathValue("name"), request)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *handler) setContextRetention(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionAdminister) {
		return
	}
	var request contextresource.RetentionRequest
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	result, err := h.manager.SetContextRetention(r.Context(), r.PathValue("namespace"), r.PathValue("name"), request)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *handler) garbageCollectContextSnapshots(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionAdminister) {
		return
	}
	result, err := h.manager.GarbageCollectContextSnapshots(r.Context(), r.PathValue("namespace"), r.PathValue("name"), r.URL.Query().Get("dryRun") == "true")
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *handler) contextLifecycleCapabilities(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionRead) {
		return
	}
	result, err := h.manager.ContextLifecycleCapabilities(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func validateResourceName(label, name string) error {
	if problems := validation.IsDNS1123Subdomain(name); len(problems) > 0 {
		return fmt.Errorf("%s must be a Kubernetes name", label)
	}
	return nil
}

func (h *handler) listContextRevisions(w http.ResponseWriter, r *http.Request) {
	result, err := h.manager.AccessContext(r.Context(), r.PathValue("namespace"), r.PathValue("name"), requestSubject(r), contextresource.PermissionRead)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, contextresource.RevisionList{Items: result.Revisions})
}

func (h *handler) publishContextRevision(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	var revision contextresource.Revision
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&revision); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateRevision(revision); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if _, err := h.manager.AccessContext(r.Context(), r.PathValue("namespace"), r.PathValue("name"), requestSubject(r), contextresource.PermissionWrite); err != nil {
		writeContextError(w, err)
		return
	}
	result, err := h.manager.PublishContextRevision(r.Context(), r.PathValue("namespace"), r.PathValue("name"), revision)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func validateRevision(revision contextresource.Revision) error {
	if matched, _ := regexp.MatchString(`^[0-9a-f]{64}$`, revision.ID); !matched {
		return errors.New("revision id must be a lowercase SHA-256 digest")
	}
	if revision.CreatedAt.IsZero() {
		return errors.New("revision creation time is required")
	}
	if strings.TrimSpace(revision.Operation) == "" {
		return errors.New("revision operation is required")
	}
	for _, source := range revision.Sources {
		if source.Context == "" || source.Type == "" {
			return errors.New("revision sources require context and type")
		}
		if matched, _ := regexp.MatchString(`^[0-9a-f]{64}$`, source.Revision); !matched {
			return errors.New("source revision must be a lowercase SHA-256 digest")
		}
	}
	return nil
}

func (h *handler) listStorageClasses(w http.ResponseWriter, r *http.Request) {
	items, err := h.manager.ListStorageClasses(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, storageclass.List{Items: items})
}

func (h *handler) listContexts(w http.ResponseWriter, r *http.Request) {
	items, err := h.manager.ListAccessibleContexts(r.Context(), r.PathValue("namespace"), requestSubject(r))
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, contextresource.List{Items: items})
}

func (h *handler) createContext(w http.ResponseWriter, r *http.Request) {
	h.createContextAs(w, r, requestSubject(r), false)
}

func (h *handler) createContextAs(w http.ResponseWriter, r *http.Request, subject contextresource.Subject, trusted bool) {
	defer r.Body.Close()
	var request contextresource.CreateRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateContext(request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	request.Owner = subject
	created, err := h.manager.CreateContext(r.Context(), request)
	if err != nil {
		writeContextError(w, err)
		return
	}
	if trusted {
		if created.StorageUID == "" {
			writeError(w, http.StatusInternalServerError, "storage_identity_unavailable", "context storage identity is unavailable")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, trustedContextResponse(created))
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *handler) getContext(w http.ResponseWriter, r *http.Request) {
	result, err := h.manager.AccessContext(r.Context(), r.PathValue("namespace"), r.PathValue("name"), requestSubject(r), contextresource.PermissionRead)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *handler) deleteContext(w http.ResponseWriter, r *http.Request) {
	h.deleteContextAs(w, r, requestSubject(r))
}

func (h *handler) deleteContextAs(w http.ResponseWriter, r *http.Request, subject contextresource.Subject) {
	if _, err := h.manager.AccessContext(r.Context(), r.PathValue("namespace"), r.PathValue("name"), subject, contextresource.PermissionAdminister); err != nil {
		writeContextError(w, err)
		return
	}
	var err error
	if r.URL.Query().Get("force") == "true" {
		err = h.manager.ForceDeleteContext(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	} else {
		err = h.manager.DeleteContext(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	}
	if err != nil {
		writeContextError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// requestSubject returns the subject that h.authenticated verified for this request.
func requestSubject(r *http.Request) contextresource.Subject {
	subject, ok := r.Context().Value(subjectKey{}).(contextresource.Subject)
	if !ok {
		panic("requestSubject called on a route without h.authenticated")
	}
	return subject
}

func explicitRequestSubject(r *http.Request) (contextresource.Subject, bool) {
	value := strings.TrimSpace(r.Header.Get("X-Context-Subject"))
	kind, name, found := strings.Cut(value, ":")
	if !found || kind == "" || name == "" {
		return contextresource.Subject{}, false
	}
	return contextresource.Subject{Kind: kind, Name: name}, true
}

func (h *handler) listContextGrants(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionAdminister) {
		return
	}
	items, err := h.manager.ListContextGrants(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, contextresource.GrantList{Items: items})
}

func (h *handler) setContextGrant(w http.ResponseWriter, r *http.Request) {
	actor := requestSubject(r)
	if !h.requireContextAccess(w, r, contextresource.PermissionAdminister) {
		return
	}
	var grant contextresource.Grant
	if err := decodeBody(w, r, &grant); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateGrant(grant); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	result, err := h.manager.SetContextGrant(r.Context(), r.PathValue("namespace"), r.PathValue("name"), grant, actor)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *handler) revokeContextGrant(w http.ResponseWriter, r *http.Request) {
	actor := requestSubject(r)
	if !h.requireContextAccess(w, r, contextresource.PermissionAdminister) {
		return
	}
	var subject contextresource.Subject
	if err := decodeBody(w, r, &subject); err != nil || !validSubject(subject) {
		writeError(w, http.StatusBadRequest, "invalid_request", "valid subject is required")
		return
	}
	result, err := h.manager.RevokeContextGrant(r.Context(), r.PathValue("namespace"), r.PathValue("name"), subject, actor)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *handler) listContextConsumers(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionRead) {
		return
	}
	items, err := h.manager.ListContextConsumers(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, contextresource.ConsumerList{Items: items})
}

func (h *handler) attachContextConsumer(w http.ResponseWriter, r *http.Request) {
	h.setConsumer(w, r, true)
}
func (h *handler) detachContextConsumer(w http.ResponseWriter, r *http.Request) {
	h.setConsumer(w, r, false)
}
func (h *handler) setConsumer(w http.ResponseWriter, r *http.Request, attached bool) {
	actor := requestSubject(r)
	if !h.requireContextAccess(w, r, contextresource.PermissionAttach) {
		return
	}
	var consumer contextresource.Consumer
	if err := decodeBody(w, r, &consumer); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if consumer.Subject == (contextresource.Subject{}) {
		consumer.Subject = actor
	}
	if !sameSubject(consumer.Subject, actor) {
		if _, err := h.manager.AccessContext(r.Context(), r.PathValue("namespace"), r.PathValue("name"), actor, contextresource.PermissionAdminister); err != nil {
			writeContextError(w, err)
			return
		}
	}
	if !validSubject(consumer.Subject) || consumer.Kind == "" || consumer.Name == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "consumer subject, kind, and name are required")
		return
	}
	if attached && consumer.AccessMode != "readOnly" && consumer.AccessMode != "readWrite" {
		writeError(w, http.StatusBadRequest, "invalid_request", "consumer accessMode must be readOnly or readWrite")
		return
	}
	if attached && consumer.AccessMode == "readWrite" {
		if _, err := h.manager.AccessContext(r.Context(), r.PathValue("namespace"), r.PathValue("name"), actor, contextresource.PermissionWrite); err != nil {
			writeContextError(w, err)
			return
		}
	}
	result, err := h.manager.SetContextConsumer(r.Context(), r.PathValue("namespace"), r.PathValue("name"), consumer, attached, actor)
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *handler) listContextAudit(w http.ResponseWriter, r *http.Request) {
	if !h.requireContextAccess(w, r, contextresource.PermissionAdminister) {
		return
	}
	items, err := h.manager.ListContextAudit(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeContextError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, contextresource.AuditList{Items: items})
}

func (h *handler) requireContextAccess(w http.ResponseWriter, r *http.Request, permission contextresource.Permission) bool {
	_, err := h.manager.AccessContext(r.Context(), r.PathValue("namespace"), r.PathValue("name"), requestSubject(r), permission)
	if err != nil {
		writeContextError(w, err)
		return false
	}
	return true
}

func decodeBody(w http.ResponseWriter, r *http.Request, output any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	return decoder.Decode(output)
}

func validSubject(subject contextresource.Subject) bool {
	switch subject.Kind {
	case "user", "agent", "workload", "service":
	default:
		return false
	}
	return strings.TrimSpace(subject.Name) != ""
}

func validateGrant(grant contextresource.Grant) error {
	if !validSubject(grant.Subject) || len(grant.Permissions) == 0 {
		return errors.New("grant requires a valid subject and permissions")
	}
	seen := map[contextresource.Permission]bool{}
	for _, permission := range grant.Permissions {
		switch permission {
		case contextresource.PermissionRead, contextresource.PermissionWrite, contextresource.PermissionAttach, contextresource.PermissionDerive, contextresource.PermissionAdminister:
		default:
			return fmt.Errorf("unsupported permission %q", permission)
		}
		if seen[permission] {
			return fmt.Errorf("duplicate permission %q", permission)
		}
		seen[permission] = true
	}
	for _, permission := range []contextresource.Permission{contextresource.PermissionWrite, contextresource.PermissionAttach, contextresource.PermissionDerive} {
		if seen[permission] && !seen[contextresource.PermissionRead] {
			return fmt.Errorf("permission %q requires read", permission)
		}
	}
	return nil
}

func sameSubject(left, right contextresource.Subject) bool {
	return left.Kind == right.Kind && left.Name == right.Name
}

func validateContext(request contextresource.CreateRequest) error {
	if len(request.Name) == 0 || len(request.Name) > 50 || !poolNamePattern.MatchString(request.Name) {
		return errors.New("name must be a lowercase Kubernetes name no longer than 50 characters")
	}
	if problems := validation.IsDNS1123Label(request.Namespace); len(problems) > 0 {
		return errors.New("namespace must be a lowercase Kubernetes name")
	}
	switch request.Type {
	case "workspace", "state", "memory", "knowledge", "artifacts":
	default:
		return errors.New("type must be workspace, state, memory, knowledge, or artifacts")
	}
	if request.Storage.Backend != "pvc" {
		return errors.New("storage.backend must be pvc")
	}
	quantity, err := resource.ParseQuantity(request.Storage.Size)
	if err != nil || quantity.Sign() <= 0 {
		return errors.New("storage.size must be a positive Kubernetes quantity")
	}
	if request.Storage.AccessMode != "ReadWriteOnce" && request.Storage.AccessMode != "ReadWriteMany" {
		return errors.New("storage.accessMode must be ReadWriteOnce or ReadWriteMany")
	}
	return nil
}

func writeContextError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, contextresource.ErrAlreadyExists):
		writeError(w, http.StatusConflict, "already_exists", err.Error())
	case errors.Is(err, contextresource.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, contextresource.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, contextresource.ErrInUse):
		writeError(w, http.StatusConflict, "in_use", err.Error())
	case errors.Is(err, contextresource.ErrFrozen):
		writeError(w, http.StatusConflict, "context_frozen", err.Error())
	case errors.Is(err, contextresource.ErrUploadInProgress):
		writeError(w, http.StatusConflict, "upload_in_progress", err.Error())
	case errors.Is(err, contextresource.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "revision_mismatch", err.Error())
	case errors.Is(err, contextresource.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", err.Error())
	case errors.Is(err, contextresource.ErrUnsupported):
		writeError(w, http.StatusNotImplemented, "unsupported", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
	}
}

func (h *handler) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
