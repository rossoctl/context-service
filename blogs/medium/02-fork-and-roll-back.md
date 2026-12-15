# Fork and roll back your agent's context

*Part 2 of 7 in the Context Service series.*

*For developers who use an agent harness. Runs locally, no cluster needed.*

In the last post, Claude added a search command to `agent-notes`, and Context Service captured each response as a revision. Now you want Claude to try something risky: move the notes index from a JSON file to SQLite.

With code, you'd make a branch. This post does the same for the agent's context. You fork it, let Claude try SQLite in the fork, keep working in the original, and throw the fork away if it fails.

## Name the version that works

A revision ID is hard to remember. A snapshot is a named, read-only copy of one revision. Take one now, while search works:

```console
$ cd ~/projects/agent-notes
$ contextctl ctx snapshot create agent-notes search-works
search-works  ready · 4a80ebbeee20 · 470 B
```

## Fork it

Make a second working copy of the code. In a Git repo, a worktree is the easy way:

```console
$ git worktree add ../agent-notes-sqlite -b sqlite
```

Then fork the context. A clone is a new, writable context that starts from a snapshot:

```console
$ contextctl ctx snapshot clone agent-notes@search-works notes-sqlite
notes-sqlite  ready · state · filesystem
└── path  /Users/you/.contexts/notes-sqlite
    └── revision  4a80ebbeee20
    └── source  agent-notes@4a80ebbeee20 · snapshot-clone
    └── Claude  1 sessions · 470 B
```

The `source` line records where the fork came from.

Put the forked session where Claude Code looks for the new copy, and attach the fork so it captures from there:

```console
$ cd ../agent-notes-sqlite
$ contextctl ctx restore notes-sqlite --harness claude --project ~/projects/agent-notes-sqlite
Restored Claude state to /Users/you/.claude/projects/-Users-you-projects-agent-notes-sqlite
Sessions: 1
Next:     cd /Users/you/projects/agent-notes-sqlite && claude --resume
$ contextctl ctx attach notes-sqlite --harness claude
Attached notes-sqlite to Claude in /Users/you/projects/agent-notes-sqlite
State will be captured automatically after completed responses.
Next: claude
```

## Work in both

In the fork, run `claude --resume` and pick the session. Claude remembers the search work, because that's where the fork started. Ask it: "Move the notes index to SQLite."

In the original folder, keep going with something else: "Add tags to notes."

Each copy captures into its own context:

```console
$ contextctl ctx revisions notes-sqlite
REVISIONS (2)
709b3ac74469  capture · claude · 2026-12-15T18:31:42Z · current
4a80ebbeee20  clone · contextctl · 2026-12-15T18:29:05Z
```

## Compare the forks

v1 has no diff command, but contexts are plain files. With the `thread` function from the last post:

```console
$ diff -U10 --label agent-notes --label notes-sqlite <(thread agent-notes) <(thread notes-sqlite)
--- agent-notes
+++ notes-sqlite
@@ -1,6 +1,6 @@
 user: Add a search command to the notes CLI. Match titles and bodies, case-insensitive.
 assistant: I added notes search. It matches titles and bodies, case-insensitive, and prints the file for each match. Tests pass.
 user: Print the matching line number too.
 assistant: Search now prints file:line for each match. I added a test for it.
-user: Add tags to notes.
-assistant: Notes now take --tag, and search can filter by tag. Tests pass.
+user: Move the notes index to SQLite.
+assistant: The index is in SQLite now and search is faster, but notes with emoji in the title break the importer. 4 tests fail.
```

The two share their history up to the snapshot, then go separate ways. The fork says emoji titles break and four tests fail.

## Shelve the fork

SQLite isn't worth it yet. Detach the fork and remove its worktree:

```console
$ contextctl ctx detach notes-sqlite --harness claude --project ~/projects/agent-notes-sqlite
Detached notes-sqlite from Claude in /Users/you/projects/agent-notes-sqlite
$ cd ~/projects/agent-notes && git worktree remove --force ../agent-notes-sqlite
```

`--force` is needed because `attach` left a `.claude/settings.local.json` behind, and Claude's SQLite edits are uncommitted. Commit them on the `sqlite` branch first if you want to keep the code.

The code is gone, but keep the `notes-sqlite` context. It's small, and it's the only record of why SQLite failed. Post 4 turns it into memory. The original context never saw the SQLite attempt.

If it had worked, you'd merge the code branch as usual and keep working in `notes-sqlite`. To delete a local context for good, remove its folder: `contextctl ctx delete` only deletes cluster contexts.

## Didn't fork first? Roll back

Sometimes you only notice the detour afterward. Restore the snapshot in place:

```console
$ contextctl ctx snapshot restore agent-notes search-works
Preserved current state as protected snapshot before-restore-20261215t182356.012493000z
agent-notes  ready · state · filesystem
└── path  /Users/you/.contexts/agent-notes
    └── revision  4a80ebbeee20
    └── Claude  1 sessions · 470 B
    └── attached to Claude  /Users/you/projects/agent-notes
```

Before it replaces anything, restore saves the current files as a protected snapshot. To undo the rollback, restore that one. `contextctl ctx snapshot list agent-notes` shows its full name.

That rolls back the context, but not Claude. Its session files in `~/.claude` still hold the detour, and the next response would capture them again. Restore won't overwrite them, so move them aside first. Run `ls ~/.claude/projects` to find your project's folder:

```console
$ mv ~/.claude/projects/-Users-you-projects-agent-notes ~/claude-old
$ contextctl ctx restore agent-notes --harness claude --project ~/projects/agent-notes
Restored Claude state to /Users/you/.claude/projects/-Users-you-projects-agent-notes
Sessions: 1
Next:     cd /Users/you/projects/agent-notes && claude --resume
```

Run `claude --resume`, and the session ends at the search work.

## What v1 doesn't do yet

- No diff command. Diffing the threads is the workaround.
- You can only snapshot the current files, not an older revision. Snapshot before you try something risky.
- No command deletes a local context. Remove its folder by hand.
- Rolling back the context doesn't touch Claude's own files. You do that step yourself.

*Next in the series: Back up your agent's context to S3.*
