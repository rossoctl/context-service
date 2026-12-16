# Back up your agent's context to S3

*Part 3 of 7 in the Context Service series.*

*For developers who want an off-machine copy of their agent's context. No Kubernetes needed.*

So far, the `agent-notes` context lives on one laptop. Lose the laptop, and you lose the search work, the tags, and the reasons behind them.

Context Service can back up a context to any S3 bucket, on its own, while you work. This post backs it up, wipes the laptop's copy, and gets it back with two commands.

## What you need

`contextctl` and Claude Code from post 1, plus an S3 bucket with credentials. Codex, OpenCode, and Pi work too. You don't need Kubernetes.

## Use a local S3 store

Against real S3, skip this section. Use your usual AWS credentials and an existing bucket.

To try it without an AWS account, run an S3-compatible store in Docker. Any one works. This one is SeaweedFS:

```console
$ docker run -d --name s3-local -p 127.0.0.1:9000:8333 \
    -e AWS_ACCESS_KEY_ID=demo -e AWS_SECRET_ACCESS_KEY=demo-secret \
    chrislusf/seaweedfs:latest server -dir=/data -s3
```

Give `contextctl` the same credentials and tell it where the store is:

```console
$ export AWS_ACCESS_KEY_ID=demo AWS_SECRET_ACCESS_KEY=demo-secret
$ export AWS_REGION=us-east-1
$ export CS_S3_ENDPOINT=http://127.0.0.1:9000
$ aws --endpoint-url $CS_S3_ENDPOINT s3 mb s3://contexts
make_bucket: contexts
```

`contextctl` reads the standard AWS credential chain. `CS_S3_ENDPOINT` points it at a local store, such as the one above, instead of AWS. Leave it unset for real S3.

## Back up

If you're starting here, create and attach the context as in post 1. Then start the backup:

```console
$ cd ~/projects/agent-notes
$ contextctl ctx backup start agent-notes --to s3://contexts/agent-notes
Backup started for agent-notes → s3://contexts/agent-notes
Every 5m0s · pid 26834
```

The target is `s3://BUCKET/PREFIX`. On AWS, the bucket has to exist. A worker runs in the background and inherits your credentials.

Work with Claude as usual. When a response finishes, the hook captures the session and the worker uploads it:

```console
$ contextctl ctx backup status agent-notes
agent-notes  Running · every 5m0s
└── s3://contexts/agent-notes
    last attempt  2026-12-15T16:25:33-07:00
    last success  2026-12-15T16:25:33-07:00 · 1 files · 811.8 KiB
    revision      a7d07f51e3b273328144628466a326e566147c84829bb311c138a974e75ff771
    log           /Users/you/.contexts/agent-notes/.backup/backup.log
```

The revision is a SHA-256 hash of the captured files. Remember it.

Look in the bucket:

```console
$ aws --endpoint-url $CS_S3_ENDPOINT s3 ls s3://contexts --recursive
2026-12-15 16:25:33         65 agent-notes/.context-service/current
2026-12-15 16:25:33     210925 agent-notes/.context-service/objects/95d093a9...2f9e.context
```

Each upload is a `.context` bundle, a compressed archive of the files plus a manifest, named by the SHA-256 of the bundle itself. That's why the object names don't match the revision in `backup status`, which hashes the captured files. `current` points at the latest one. It moves only after the upload is read back and checked. A failed upload leaves the last good copy in place.

The bundle is compressed, so the 811.8 KiB session takes about 206 KiB in the bucket. Each new revision adds another object.

## Wipe the local copy

Hash the session file so you can compare later:

```console
$ shasum -a 256 ~/.claude/projects/*agent-notes/*.jsonl
3f49dfee890155efeae0b3097978cd6b1bb9fc94426ea15c83fc3d0017cb757c  ...agent-notes/d1fab697-8cee-49c9-854a-a462d8adb32a.jsonl
```

Stop the worker. Then delete the context and Claude's session files, as if the laptop were gone:

```console
$ contextctl ctx backup stop agent-notes
Backup stopped for agent-notes
$ rm -rf ~/.contexts/agent-notes ~/.claude/projects
$ contextctl ctx list --backend filesystem

FILESYSTEM CONTEXTS (1)
notes-sqlite  ready · state · filesystem
...
```

Only the shelved fork from post 2 is left.

Don't run that `rm` until `backup status` shows a success. It deletes every Claude session on the machine, not just this project's.

## Restore

Pull the context from S3:

```console
$ contextctl ctx sync pull s3://contexts/agent-notes --name agent-notes
Downloading 100%  206.0 KiB / 206.0 KiB  184.0 MiB/s  00:00
Synced s3://contexts/agent-notes to local context agent-notes
agent-notes  ready · state · filesystem
└── path  /Users/you/.contexts/agent-notes
    └── revision  a7d07f51e3b2
    └── Claude  1 sessions · 811.8 KiB
```

The revision is the `a7d07f51e3b2` the backup reported. Pull checks the object against its hash before it imports anything.

Put the session back where Claude Code looks for it:

```console
$ contextctl ctx restore agent-notes --harness claude --project ~/projects/agent-notes
Restored Claude state to /Users/you/.claude/projects/-Users-you-projects-agent-notes
Sessions: 1
Next:     cd /Users/you/projects/agent-notes && claude --resume
$ shasum -a 256 ~/.claude/projects/*agent-notes/*.jsonl
3f49dfee890155efeae0b3097978cd6b1bb9fc94426ea15c83fc3d0017cb757c  ...agent-notes/d1fab697-8cee-49c9-854a-a462d8adb32a.jsonl
```

Same hash as before the wipe. Run `claude --resume` and pick the session.

The backup config was deleted with the context, so start it again. Export the S3 settings first if this is a new shell:

```console
$ contextctl ctx backup start agent-notes --to s3://contexts/agent-notes
```

## Things to know

If the bucket doesn't exist, `backup start` still succeeds. On AWS, the error shows up in `backup status` as a `last error` line ending in `NoSuchBucket`. Some local stores, including SeaweedFS, create the bucket for you instead.

Pull won't replace a context that already exists. Delete it or use another `--name`.

v1 captures everything in the project's Claude folder, with no filtering or redaction. Anyone who can read the bucket can read your sessions. Lock the bucket down.

## Clean up

```console
$ contextctl ctx backup stop agent-notes
$ docker rm -f s3-local
```

*Next in the series: Turn your agent's sessions into memory.*
