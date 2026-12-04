# Medium series outline (draft)

A Medium series for the [rossoctl publication](https://medium.com/rossoctl-the-agentic-platform), for anyone who uses agent harnesses like Claude Code or Codex.

1. **Capture.** Your harness backs up its context to a PVC in the cloud on its own, and you restore it on another device. v1 captures everything. Unlike the big AI labs' tools, this is open source.
2. **Versioning.** Browse what was captured, diff two versions, and roll back.
3. **S3 backup and restore.** Back up to S3, wipe the local copy, and restore it.
4. **Delegating local agent work to Moca.** A local agent uses the delegation skill to hand work to Moca sandboxes. The skill was shown at KubeCon, and Moca is open source.
5. **Context as infrastructure.** Agent context deserves its own durable layer, separate from any one tool.
