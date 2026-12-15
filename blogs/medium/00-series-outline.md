# Medium series outline (draft)

A Medium series for the [rossoctl publication](https://medium.com/rossoctl-the-agentic-platform), for anyone who uses agent harnesses like Claude Code or Codex.

The series uses progressive disclosure. Each post adds one capability, on your laptop first. Kubernetes comes last.

One example runs through every post: `agent-notes`, a small notes CLI. You ask Claude Code to add a search command. That works. Then you ask it to move the index to SQLite, and it goes off track.

1. **Capture and inspect.** What agent context is, in three sentences. Attach a context to Claude Code, work, and read what was captured: revisions and the session itself. No cluster.
2. **Fork and roll back.** Name the version where search works. Fork it into a second copy of the project and try SQLite there, while the first copy keeps going. Diff the two forks and drop the one that failed.
3. **Move it to another machine.** Back the context up to S3, wipe the laptop's copy, and restore it. No Kubernetes.
4. **Memory and knowledge.** Derive memory from the sessions ("SQLite broke emoji titles, so we kept the JSON index"). Derive knowledge, search it, and trace a result back to its source revision. Depends on the fix for #76.
5. **Share it on Kubernetes.** Back the context up to a PVC, grant a teammate access, and have them pull it. Kubernetes enters here, once the reader knows what context is worth sharing.
6. **Delegate work to Moca.** A local agent uses the `moca-delegate-task` skill to hand work to Moca sandboxes. The skill was shown at KubeCon, and Moca is open source.
7. **Context as infrastructure.** Why agent context deserves its own durable layer, separate from any one tool. Each point refers back to something the reader already ran.
