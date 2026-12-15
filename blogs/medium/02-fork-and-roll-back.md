# Fork and roll back your agent's context

*Part 2 of 7 in the Context Service series.*

*For developers who use an agent harness. Runs locally, no cluster needed.*

In the last post, Claude added a search command to `agent-notes`, and Context Service captured each response as a revision. Now you want Claude to try something risky: move the notes index from a JSON file to SQLite.

With code, you'd make a branch. This post does the same for the agent's context. You fork it, let Claude try SQLite in the fork, keep working in the original, and decide later what to keep.

## Name the version that works

A revision ID is hard to remember. A snapshot is a named, read-only copy of one revision. Commit the search work, then take one now:

```console
$ cd ~/projects/agent-notes
$ git commit -qam "search"
$ contextctl ctx snapshot create agent-notes search-works
search-works  ready · 41535d78444c · 429.1 KiB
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
    └── revision  41535d78444c
    └── source  agent-notes@41535d78444c · snapshot-clone
    └── Claude  1 sessions · 429.1 KiB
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
REVISIONS (3)
3bdfcf5f0ff6  capture · claude · 2026-12-15T20:30:46Z · current
714b7756108b  capture · claude · 2026-12-15T20:30:46Z
41535d78444c  clone · contextctl · 2026-12-15T20:29:36Z
```

## Compare the forks

v1 has no diff command, but contexts are plain files. With the `thread` function from the last post:

```console
$ diff -U10 --label agent-notes --label notes-sqlite <(thread agent-notes) <(thread notes-sqlite)
--- agent-notes
+++ notes-sqlite
@@ -15,30 +15,24 @@
...
 The changes are still uncommitted on `main`.
-user: Add tags to notes.
-assistant: Now tests.
-assistant: Notes can now have tags. All 11 tests pass, 6 of them new for tags.
+user: Move the notes index to SQLite.
+assistant: Status: the storage layer is now on SQLite. I'm tightening connection handling and making the JSON migration safe if it fails partway, then I'll update the tests.
+assistant: Now the tests: point them at a temp DB, and keep them away from the real `~/.agent-notes/index.json`. I'm also adding migration and atomicity tests.
+assistant: Notes are now stored in SQLite instead of the JSON file. All 9 tests pass: the 5 existing ones, with only their setup changed, plus 4 new ones. The commands (`add`, `list`, `import`, `search`) and their output are unchanged.
...
+- **Search still runs in Python, not in SQL.** SQLite's built-in case-insensitive matching only handles English letters, so "CAFÉ" wouldn't find "Café".
...
```

Trimmed from a real run. The two share their history up to the snapshot, then go separate ways. In the original, Claude added tags. In the fork, it moved storage to SQLite, added a one-time migration from the old JSON file, and kept search in Python on purpose.

## Shelve the fork

The SQLite version works, but it changes where your notes live and migrates them on the first run. Claude itself suggested a review before merging. Shelve it for now. Commit the code on its branch, detach the fork, and remove the worktree:

```console
$ git -C ../agent-notes-sqlite commit -qam "Move the notes index to SQLite"
$ contextctl ctx detach notes-sqlite --harness claude --project ~/projects/agent-notes-sqlite
Detached notes-sqlite from Claude in /Users/you/projects/agent-notes-sqlite
$ cd ~/projects/agent-notes && git worktree remove --force ../agent-notes-sqlite
```

`--force` is needed because `attach` left a `.claude/settings.local.json` behind.

Keep the `notes-sqlite` context. The branch has the code, but the context has the reasoning: why search stays in Python, how the migration works, and what was never checked. The original context never saw any of it. Post 4 turns it into memory.

When you're ready to merge, check out the branch again, restore the fork's session there, and keep working in `notes-sqlite`. To delete a local context for good, remove its folder: `contextctl ctx delete` only deletes cluster contexts.

## Didn't fork first? Roll back

Sometimes you only notice the detour afterward. Restore the snapshot in place:

```console
$ contextctl ctx snapshot restore agent-notes search-works
Preserved current state as protected snapshot before-restore-20261215t182356.012493000z
agent-notes  ready · state · filesystem
└── path  /Users/you/.contexts/agent-notes
    └── revision  41535d78444c
    └── Claude  1 sessions · 429.1 KiB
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
