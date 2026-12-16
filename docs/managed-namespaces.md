# Managed namespaces

Context Service stores Contexts as PVCs and runs short-lived helper Pods in the namespace of each
Context. It only works in namespaces you list, and its Kubernetes access covers only those
namespaces.

## How it is enforced

- **API.** `CS_MANAGED_NAMESPACES` is a comma-separated list of namespaces. When it is not set, the
  list is the Deployment's own namespace. The API answers a request for any other namespace with
  `403 namespace_not_managed` and makes no Kubernetes call for it. This covers paths with
  `{namespace}` and the `namespace` field of create requests.
- **RBAC.** [`deploy/context-service.yaml`](../deploy/context-service.yaml) defines the
  `context-service-managed-namespace` ClusterRole: PVCs, ConfigMaps, Pods, `pods/exec`, and
  VolumeSnapshots. It is never bound cluster-wide. Each managed namespace gets a RoleBinding to it,
  which grants those rules in that namespace only. The only cluster-wide grant is
  `context-service-discovery`, which reads StorageClasses and VolumeSnapshotClasses.
- **Admission (optional).**
  [`deploy/context-service-admission-policy.yaml`](../deploy/context-service-admission-policy.yaml)
  is a ValidatingAdmissionPolicy (Kubernetes 1.30+). It lets the `context-service` ServiceAccount
  create only helper-shaped Pods: the helper labels, one container, a digest-pinned image, no
  service-account token, no host namespaces, non-root, and one PVC volume. With the policy
  installed, `CS_UPLOAD_IMAGE` must be a digest reference. The policy matches the ServiceAccount
  `system:serviceaccount:context-service:context-service`. If you deploy to another namespace,
  change that name in the policy, or it does not apply.

Context Service cannot create or exec into Pods outside its managed namespaces, and it cannot read
Secrets anywhere.

## Add a namespace

1. Bind the namespaced permissions in the new namespace:

   ```bash
   kubectl create rolebinding context-service-managed-namespace -n team1 \
     --clusterrole=context-service-managed-namespace \
     --serviceaccount=context-service:context-service
   ```

2. Add the namespace to the Deployment, keeping the existing entries:

   ```bash
   kubectl -n context-service set env deployment/context-service \
     CS_MANAGED_NAMESPACES=context-service,team1
   ```

3. If the image is in a private registry, create the helper pull Secret in the new namespace. See
   [Private registries](context-upload.md#private-registries).

To remove a namespace, drop it from `CS_MANAGED_NAMESPACES` and delete the RoleBinding. Contexts
that already exist there stay in place, but the API no longer serves them.

## Remove the cluster-wide binding

If your cluster has a `context-service-workspaces` ClusterRole and ClusterRoleBinding, they grant
the namespaced permissions in every namespace. `kubectl apply` does not delete them. First add every
namespace that holds Contexts to `CS_MANAGED_NAMESPACES` and give each one the RoleBinding, then
delete them:

```bash
kubectl delete clusterrolebinding,clusterrole context-service-workspaces --ignore-not-found
```
