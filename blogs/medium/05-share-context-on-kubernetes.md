# Share your agent's context on Kubernetes

*Part 5 of 7 in the Context Service series.*

*For developers whose team runs Kubernetes. The post sets up a local kind cluster, so no prior cluster is needed.*

So far, everything has run on your laptop. The `agent-notes` context has a history, a shelved fork, a copy in S3, and memory derived from it. Now a teammate, Bob, is picking up the project. He should get the context too: why search works the way it does, and why the SQLite attempt was dropped.

S3 gave you a private copy. A Kubernetes cluster gives the context an owner, and lets that owner grant access to other people. This post backs `agent-notes` up to a PVC, a Kubernetes PersistentVolumeClaim, which is a named piece of cluster storage. Then it grants Bob access, and Bob pulls the context.

A local kind cluster stands in for your team's cluster. The commands are the same against a real one.

## What you need

Docker, kind, kubectl, and Go, plus `contextctl` and the `agent-notes` context from earlier posts.

## Start a cluster with Context Service

```console
$ git clone https://github.com/rossoctl/context-service
$ cd context-service
$ make kind-up
$ export CS_STORAGE_CLASS=local-path
```

`make kind-up` creates a kind cluster and deploys Context Service at `http://127.0.0.1:8080`, where `contextctl` looks by default. `CS_STORAGE_CLASS` makes new PVCs use the local-path provisioner it installs.

## Say who you are

The service records who owns each context. `contextctl` sends your identity from `CS_SUBJECT`:

```console
$ export CS_SUBJECT=user:alice
```

On a real cluster, a gateway in front of the service sets this from your login. The demo cluster trusts the header as is.

## Create the PVC

The cluster copy is a context backed by a PVC:

```console
$ contextctl ctx create agent-notes-cloud --type state
Context
  Name:               agent-notes-cloud
  Namespace:          context-service
  Type:               state
  Status:             provisioning
  Storage:            1Gi ReadWriteOnce
  Storage class:      local-path
  Kubernetes resource: pvc/context-agent-notes-cloud
...
```

It says `provisioning` at first. kind's storage class binds the PVC when something mounts it, and the first backup does that.

## Back it up

This is the same backup worker as post 3, with a different target:

```console
$ contextctl ctx backup start agent-notes --to pvc://context-service/agent-notes-cloud
Backup started for agent-notes → pvc://context-service/agent-notes-cloud
Every 5m0s · pid 99024
```

The target is `pvc://NAMESPACE/CONTEXT`. A context backs up to one target at a time. If the S3 backup from post 3 is still running, `backup start` says so. Stop it first with `contextctl ctx backup stop agent-notes`.

Now ask Claude one more thing in the project. Each finished response lands in the cluster a few seconds later. The first push binds the PVC, so it takes a little longer.

<!-- TODO(#77): switching an existing backup to a new target doesn't push the current revision until the next capture (cmd/contextctl/backup.go:294 compares against the old target's status). If that's fixed before publishing, drop "ask Claude one more thing". -->

```console
$ contextctl ctx backup status agent-notes
agent-notes  Running · every 5m0s
└── pvc://context-service/agent-notes-cloud
    last attempt  2026-12-15T10:57:31-07:00
    last success  2026-12-15T10:57:31-07:00 · 1 files · 1.7 KiB
    revision      f02cd6a6110633075ec1f9004663f9dc34ad3c5d743c55fb2acc86d6f14ed20b
    log           /Users/you/.contexts/agent-notes/.backup/backup.log
$ contextctl ctx revisions agent-notes-cloud --backend pvc
REVISIONS (1)
f02cd6a61106  capture · claude · 2026-12-15T17:57:27Z · current
```

The cluster's revision matches the local one, down to who made it and when.

## Grant Bob access

Right now only Alice can see the context. Grant Bob read access:

```console
$ contextctl ctx grant agent-notes-cloud --subject user:bob --permissions read
Granted read to user:bob on agent-notes-cloud
```

Permissions are `read`, `write`, `attach`, `derive`, and `administer`. A lookup by someone without access returns 404, so it doesn't even reveal that the context exists.

## Bob pulls it

Open a second terminal in your context-service clone, keep the first one open, and play Bob. A fresh home directory stands in for his laptop:

```console
$ export PATH="$HOME/.local/bin:$PATH" KUBECONFIG=$HOME/.kube/config
$ export HOME=$(mktemp -d) CS_SUBJECT=user:bob
$ mkdir -p ~/projects/agent-notes && cd ~/projects/agent-notes
$ contextctl ctx sync pull agent-notes-cloud --name agent-notes
Downloading 100%  ...
Synced pvc/context-agent-notes-cloud in namespace context-service to local context agent-notes
agent-notes  ready · state · filesystem
└── path  /var/folders/.../.contexts/agent-notes
    └── revision  f02cd6a61106
    └── Claude  1 sessions · 1.7 KiB
```

Same revision as Alice's. Pull checks the bundle against its hash before it imports anything, and it won't replace a context that already exists.

Bob restores the session and picks up where Alice left off:

```console
$ contextctl ctx restore agent-notes --harness claude --project ~/projects/agent-notes
Restored Claude state to /var/folders/.../.claude/projects/-private-var-folders-...-projects-agent-notes
Sessions: 1
Next:     cd /var/folders/.../projects/agent-notes && claude --resume
```

Before the grant, the same pull fails with `context resource not found`, the same error as for a context that doesn't exist.

## Things to know

- The grant controls lookups through Context Service. But pull copies the bundle through a short-lived Pod, using the caller's own kubectl access, so pulling needs access to the namespace. Anyone with that access can also read the PVC directly. In v1, treat namespace access as the real boundary.
- The demo trusts `CS_SUBJECT`. A real deployment needs a gateway that sets a verified identity.
- Backup is one-way. It copies the local context to the cluster. It doesn't pull Bob's changes back.
- v1 captures everything, with no filtering or redaction. Anyone you grant can read every session, including tool output.

## Clean up

In the first terminal:

```console
$ contextctl ctx backup stop agent-notes
$ make kind-down
```

*Next in the series: Hand off your agent's work to Moca.*
