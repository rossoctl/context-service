# Treat your agent's context as infrastructure

*Part 7 of 7 in the Context Service series.*

*For people building or running agent platforms, and anyone who wants the reasoning behind the first six posts.*

Your agent's work shouldn't disappear when a session ends, a laptop closes, or you switch tools.

A prompt is temporary. The material around it is not: the session files, the repo the agent edited, the decisions it made, and the patch it produced. Today that material is scattered. Some of it sits in a project folder. Some stays in the directory of your harness, the agent tool you run, like Claude Code or Codex. Some of it dies with a sandbox. Switch laptops, and the next agent starts from zero.

Context Service treats that material as infrastructure. It gives the work a name, a history, and storage you control, separate from any one harness.

## Context has five layers

This is not the model's context window. It is the context an agentic system uses:

> Context = Execution + Workspace + Memory + Knowledge + Artifacts

In the API, each layer is a context `type`. Execution is the `state` type, the one you captured in the first post.

![Five layers of agent context: execution (API type state), workspace, memory, knowledge, and artifacts.](images/07-five-layers-of-context.png)

- **Execution** (`state`) is the active session: prompts, tool history, and conversation. `contextctl ctx restore agent-notes --harness claude` puts it back so you can run `claude --resume`.
- **Workspace** (`workspace`) is where the work happens: the repo, sandbox files, and source the agent is editing.
- **Memory** (`memory`) is experience you want to keep past one session. `contextctl ctx derive memory agent-notes --agent claude` builds `agent-notes-memory` from captured state. It runs your `claude` or `codex` CLI once, non-interactively, in an empty temp directory. It costs model usage, only those two harnesses are supported, and it leaves the source unchanged.
- **Knowledge** (`knowledge`) is searchable records distilled from state or memory. `contextctl ctx derive knowledge --from agent-notes-memory --from notes-sqlite-memory --name agent-notes-knowledge` builds it, with one model call per source. `contextctl ctx search agent-notes-knowledge "..."` queries it.
- **Artifacts** (`artifacts`) are published, immutable outputs: a patch, a report, a dataset. A workspace stays mutable while the agent works. An artifact does not. Publish one from a workspace or state context with `contextctl ctx artifact publish CONTEXT PATH --from SOURCE`.

These layers are related but distinct. A workspace is not automatically memory, and a pile of memories is not automatically knowledge. Each one has different needs for change, retention, sharing, and trust.

Derive, search, lineage, and artifacts work on local contexts today.

## Storage is not enough

A PVC or an S3 bucket keeps the bytes. It's what `contextctl ctx backup start agent-notes --to s3://contexts/agent-notes` did in post 3, and what the PVC backup did in post 5. Storage alone does not say what the files mean, who they belong to, or which copy is current.

Context infrastructure adds five things on top of storage:

- **Ownership.** A context has an identity that is not its storage path. The service authorizes the `X-Context-Subject` header, a `kind:name` value such as `user:alice`. The CLI sends it from `CS_SUBJECT`. If you don't set one, the service treats you as `user:anonymous`. Context Service does not verify who the subject is. It trusts the header, so a production gateway has to inject a verified subject. The trusted routes Moca calls to create contexts and move bundles are stricter: they need a control-plane bearer token, and they reject a missing subject and `user:anonymous`.
- **Sharing.** `contextctl ctx grant agent-notes-cloud --subject user:bob --permissions read,attach` is how someone else gets access. Unauthorized lookups return 404, so they don't reveal that the context exists. Grants apply to PVC-backed contexts in a shared cluster.
- **Versioning.** Each recorded version gets a revision ID, a SHA-256 digest of the context's files. `contextctl ctx revisions agent-notes` lists them. On a local context, `contextctl ctx snapshot restore agent-notes search-works` rolls back. Before it overwrites the current files, it saves them as a snapshot you can go back to. You can't restore a PVC-backed context that way. Clone the snapshot into a new context instead.
- **Provenance.** When you derive memory or knowledge, the new context records the exact source and revision. `contextctl ctx lineage notes-sqlite-memory` shows that link. If the source changes later, the earlier result still explains what produced it.
- **Lifecycle.** The context can outlive the process that created it. In a cluster, a normal delete fails while a consumer is attached: a pod that mounts the context's PVC, or a consumer declared through the API. `--force` overrides it.

Backup and sync run on your machine, in `contextctl`, not in the Context Service process. The service holds ownership records, the PVC, revisions, and grants. Your laptop runs `backup start` and `sync pull`, using a short-lived helper pod when the target is a PVC.

## Keep the runtime and the context separate

Harnesses and runtimes change quickly. Durable context should not. It has to outlive any one tool and move between machines, clusters, and people.

Context Service does not schedule sandboxes or run the agent. [Moca](https://github.com/rossoctl/moca), an open-source service that runs AI coding agents' work in sandboxes, does that. When you delegated work to a Moca sandbox, Moca copied a frozen context revision into the sandbox. It did not mount the Context Service PVC. If a Moca workload has its own sandboxes with a mounted volume, an opt-in feature, Moca seeds that volume from the bundle.

Restore does not translate state between harnesses. A Claude Code capture restores into Claude Code, not into Codex.

Agent platforms can share this context layer and keep innovating on planning, tools, and execution.

## What is still open

Context Service is an early prototype, and its API is still evolving:

- **Identity.** A header plus a trusted gateway is enough for a prototype. It is not a complete authentication system.
- **Multi-user isolation.** Grants and Moca's separate sandboxes are a start. They don't yet cover every way two people, or two agents, should share a cluster.
- **Backend choice.** A context lives on the local filesystem or on a PVC, and you can back it up or sync it to S3. The lifecycle is not the same on each one, and which backend fits which layer is still a design question.
- **Collaboration and revision handoff.** How do you hand someone a specific revision so they can continue the work? When should several sandboxes get clones of one revision, rather than one shared writable tree?
- **Knowledge quality.** `derive knowledge` produces searchable files with lineage. It does not judge whether that knowledge is right, current, or safe to reuse.
- **Promotion.** Results do not move themselves from a temporary sandbox into durable memory or knowledge. That path from a delegated run back into those layers is unfinished.

Each of these needs the same answers: who owns the context, who may use it, and how you can tell where a result came from.

The central idea is already useful. Give the work a durable home, a history, and a path to become something the next agent can reuse. ChatGPT, Claude, and Grok keep that history inside their own products. [Context Service](https://github.com/rossoctl/context-service) is open source, and it keeps the context in storage you control.
