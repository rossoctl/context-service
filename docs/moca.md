# Moca integration

[Moca](https://github.com/rossoctl/moca) runs AI coding agents' work in sandboxes. Context Service
stores the context that work starts from.

```text
Local agent --> Moca workload          --> sandboxes that run tasks
Moca        --> Context Service /v1/contexts --> frozen bundle copied into each sandbox
```

No pod mounts the Context PVC. Moca gets context into a sandbox in one of two ways:

- **Bundle delivery** for Moca's shared sandboxes. This is the default.
- **Per-workload volume** for workloads created with `--sandboxes N --mount …` (shipped in
  [rossoctl/moca#476](https://github.com/rossoctl/moca/issues/476)). Moca's provisioner seeds a
  volume of its own from the frozen bundle. The operator has to enable per-workload sandboxes.

Moca's side of the integration is described in its
[context workflows guide](https://github.com/rossoctl/moca/blob/main/docs/harness/concepts/context-workflows.md).

## Bundle delivery

Moca creates the Context, has the client upload a bundle, freezes the revision, and downloads that
revision as a bundle that it copies into the sandbox. Every task in the workload starts from the
same files. See [How context uploads work](context-upload.md).

## Per-workload volume

For a workload with its own sandboxes, Moca's provisioner creates the pods and a volume, and seeds
the volume from the same frozen bundle. The volume belongs to Moca, not to Context Service.

## Who owns what

Moca owns sandbox creation, routing, and the workload's own storage. Context Service owns the
context's lifecycle, revisions, snapshots, and access. Backup and sync run in `contextctl`, on the
client.

Deleting a Moca workload deletes its Context too. Because no pod mounts the Context PVC, the rule
that blocks deleting a context while it has consumers doesn't apply to Moca's contexts.

## Migration from sandbox pools

Earlier integrations called `/v1/sandbox-pools` so that Context Service created Sandboxes and
workspace PVCs. That API has been removed. See [Removed: sandbox pools](api.md#removed-sandbox-pools).
