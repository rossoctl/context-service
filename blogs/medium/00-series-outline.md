# Medium series outline (draft)

A Medium series for the [rossoctl publication](https://medium.com/rossoctl-the-agentic-platform), for anyone who uses agent harnesses like Claude Code or Codex.

The series uses progressive disclosure. Each post adds one capability, on your laptop first. Kubernetes comes last.

One example runs through every post: `agent-notes`, a small notes CLI. You ask Claude Code to add a search command. That works. Then you ask it to move the index to SQLite, a bigger change you're not ready to merge.

1. **See what your coding agent remembers.** What agent context is, in three sentences. Attach a context to Claude Code, work, and read what was captured: revisions and the session itself. No cluster.
2. **Fork and roll back your agent's context.** Name the version where search works. Fork it into a second copy of the project and try SQLite there, while the first copy keeps going. Diff the two forks and shelve the SQLite one until it's reviewed.
3. **Back up your agent's context to S3.** Back the context up to S3, wipe the laptop's copy, and restore it. No Kubernetes.
4. **Turn your agent's sessions into memory.** Derive memory from the sessions ("search stays in Python, because SQLite's case-insensitive matching only handles ASCII"). Derive knowledge, search it, and trace a result back to its source revision. Uses the derive input fix from #78.
5. **Share your agent's context on Kubernetes.** Back the context up to a PVC, grant a teammate access, and have them pull it. Kubernetes enters here, once the reader knows what context is worth sharing.
6. **Hand off your agent's work to Moca.** A local agent uses the `moca-delegate-task` skill to hand work to Moca sandboxes. The skill was shown at KubeCon, and Moca is open source.
7. **Treat your agent's context as infrastructure.** Why agent context deserves its own durable layer, separate from any one tool. Each point refers back to something the reader already ran.
