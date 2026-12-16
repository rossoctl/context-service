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
```

`make kind-up` creates a kind cluster, deploys Context Service at `http://127.0.0.1:8080`, and makes demo sign-in tokens for a few users, Alice and Bob among them.

## Sign in

Every call to the service needs a token, and the service records who owns each context from it. Sign in as Alice with her demo token:

```console
$ eval "$(hack/kind-quickstart.sh env user:alice)"
$ contextctl whoami
user:alice
```

`env` prints three exports: `CS_URL`, Alice's `CS_TOKEN`, and `CS_STORAGE_CLASS=local-path`, which makes new PVCs use the local-path provisioner the cluster installs.

If `env` says `no demo token for user:alice`, your quickstart cluster is from an older checkout, from before Alice and Bob had tokens. Recreate it with `make kind-down` and `make kind-up`.

On a real cluster, you run `contextctl login` instead, and your identity comes from your identity provider's token. Nothing you set yourself can change who you are. The service ignores a subject header from you. Only Moca, which holds the control-plane token, can act for another user.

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
Every 5m0s · pid 78776
```

The target is `pvc://NAMESPACE/CONTEXT`. A context backs up to one target at a time. If the S3 backup from post 3 is still running, `backup start` says `backup is already running`. Stop it first with `contextctl ctx backup stop agent-notes`.

The worker pushes the current revision to the new target right away. The first push binds the PVC, so it takes a few seconds. After that, each finished Claude response lands in the cluster a few seconds later.

```console
$ contextctl ctx backup status agent-notes
agent-notes  Running · every 5m0s
└── pvc://context-service/agent-notes-cloud
    last attempt  2026-12-16T16:12:18-07:00
    last success  2026-12-16T16:12:33-07:00 · 1 files · 800.8 KiB
    revision      a2c4fefaa0cd817e579d7013a8d7cf52031c8a0631ba76132b4fb3000600d89e
    log           /Users/you/.contexts/agent-notes/.backup/backup.log
$ contextctl ctx revisions agent-notes-cloud --backend pvc
REVISIONS (1)
a2c4fefaa0cd  capture · claude · 2026-12-16T23:11:57Z · current
```

The cluster's revision matches the local one, down to who made it and when. It's the same revision post 3 restored from S3.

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
$ eval "$(hack/kind-quickstart.sh env user:bob)"
$ export HOME=$(mktemp -d)
$ mkdir -p ~/projects/agent-notes && cd ~/projects/agent-notes
$ contextctl whoami
user:bob
$ contextctl ctx sync pull agent-notes-cloud --name agent-notes
Downloading 100%  202.3 KiB / 202.3 KiB  1.4 MiB/s  00:00
Synced pvc/context-agent-notes-cloud in namespace context-service to local context agent-notes
agent-notes  ready · state · filesystem
└── path  /var/folders/.../.contexts/agent-notes
    └── revision  a2c4fefaa0cd
    └── Claude  1 sessions · 800.8 KiB
```

Same revision as Alice's. Pull checks the bundle against its hash before it imports anything, and it won't replace a context that already exists.

Bob restores the session and picks up where Alice left off:

```console
$ contextctl ctx restore agent-notes --harness claude --project ~/projects/agent-notes
Restored Claude state to /var/folders/.../.claude/projects/-private-var-folders-...-projects-agent-notes
Sessions: 1
Next:     cd /var/folders/.../projects/agent-notes && claude --resume
```

Before the grant, the same pull fails with `get remote context agent-notes-cloud: context resource not found`, the same error as for a context that doesn't exist.

## Things to know

- The grant controls lookups through Context Service. But pull copies the bundle through a short-lived Pod, using the caller's own kubectl access, so pulling needs access to the namespace. Anyone with that access can also read the PVC directly. In v1, treat namespace access as the real boundary.
- Demo tokens never expire, and only a restart revokes them. Use them only on a local cluster. A shared cluster needs an OIDC provider, and people sign in with `contextctl login`. The [authentication guide](https://github.com/rossoctl/context-service/blob/main/docs/authentication.md) covers the setup.
- Backup is one-way. It copies the local context to the cluster. It doesn't pull Bob's changes back.
- v1 captures everything, with no filtering or redaction. Anyone you grant can read every session, including tool output.

## Clean up

In the first terminal:

```console
$ contextctl ctx backup stop agent-notes
$ make kind-down
```

*Next in the series: Hand off your agent's work to Moca.*
