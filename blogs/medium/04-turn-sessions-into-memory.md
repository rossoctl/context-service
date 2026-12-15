# Turn your agent's sessions into memory

*Part 4 of 7 in the Context Service series.*

*For developers who use Claude Code or Codex. Runs locally, no cluster needed. Each derive step makes one model call.*

Two contexts now hold the project's story. `agent-notes` has the search command and the tags. `notes-sqlite`, the fork you shelved in post 2, has the SQLite version and the reasoning behind it. Both hold that story as raw session files: prompts, tool calls, and every file Claude read. The two sessions together are over 1 MiB.

The next agent that picks up the SQLite branch doesn't need every line. It needs what was decided and what's still open. For example, search stays in Python on purpose, and the migration was never run against real notes. This post turns the sessions into that.

## Derive memory

Memory is a short, durable summary of what happened and why. `derive memory` builds it from one captured context. Run it on both:

```console
$ cd ~/projects/agent-notes
$ contextctl ctx derive memory agent-notes --agent claude
Input: normalized, 26.8 KiB sent from 1 file (525.8 KiB before normalization)
Generated agent-notes-memory from agent-notes@26b0d41f06d2
Memory: /Users/you/.contexts/agent-notes-memory/memory/MEMORY.md
Generator: claude
$ contextctl ctx derive memory notes-sqlite --agent claude
Input: normalized, 32.6 KiB sent from 1 file (596.0 KiB before normalization)
Generated notes-sqlite-memory from notes-sqlite@3bdfcf5f0ff6
Memory: /Users/you/.contexts/notes-sqlite-memory/memory/MEMORY.md
Generator: claude
```

It runs your own `claude` CLI once, non-interactively, in an empty temporary folder. `--agent codex` uses Codex instead. Those are the only two for now. The source context isn't changed.

Before it calls the model, it trims the sessions down to the conversation. Your prompts and Claude's replies are kept. Tool calls and their output, such as every file Claude read, are cut to their first and last few hundred bytes. Thinking is dropped. The `Input:` line says how much was sent: here about 5% of what was captured.

To send everything as captured, add `--raw`. To derive from some sessions only, add `--session ID` for each one.

## Read it

Each memory is a Markdown file. Here's part of the fork's, from a real run:

```console
$ cat ~/.contexts/notes-sqlite-memory/memory/MEMORY.md
# agent-notes: Durable Memory (source context: notes-sqlite)
...
## Feature: SQLite Storage (uncommitted on the `sqlite` branch)
- **Database:** `~/.agent-notes/notes.db`. The `NOTES_DB` environment variable overrides the path. There is one table, `notes`, with columns id, title and body.
- **Migration:** the first time the app runs without a notes table, it copies the legacy JSON index into the database.
...
- **Search:** it still runs in Python on purpose. SQLite's built-in case-insensitive matching (`LIKE`/`NOCASE`) only handles ASCII letters, so it would miss "CAFÉ" vs "Café".
...
## Unresolved / Next Steps
- The SQLite changes are not committed yet.
- They have only been checked through the tests, never against a real `~/.agent-notes/index.json`. The user was advised to back up `index.json` and check `notes list` after the first real run.
...
```

Your output will differ. It's a model's summary.

In post 2, the reason search stays in Python was one bullet in a long reply in a fork nobody would open again. Now it's a line the next agent will read.

The memory says the SQLite changes aren't committed. That was true at the end of the session. You committed them afterward, outside Claude, so the session never saw it. Memory only knows what the session knew.

## Derive knowledge

Memory is one summary per context. Knowledge splits what was learned into separate records you can search, across several contexts. Build it from both memories:

```console
$ contextctl ctx derive knowledge --from agent-notes-memory --from notes-sqlite-memory --name agent-notes-knowledge
Input: normalized, 3.1 KiB sent from 1 file (3.1 KiB before normalization)
Input: normalized, 3.9 KiB sent from 1 file (3.9 KiB before normalization)
Generated agent-notes-knowledge from 2 contexts
Records: 17 (0 reused)
Knowledge: /Users/you/.contexts/agent-notes-knowledge/knowledge
```

That makes one model call per source. Run it again after more work, and records from sources that haven't changed are reused.

## Search it

```console
$ contextctl ctx search agent-notes-knowledge "sqlite"

RESULTS (5)
...
2. Why search stays in Python instead of SQL
   Search still runs in Python on purpose. SQLite's LIKE/NOCASE case-insensitive matching only handles ASCII letters, so it would miss Unicode cases like CAFÉ vs Café. An FTS index would only be worth adding with a large number of notes.
   source  notes-sqlite-memory@f4c13f11825e · memory/MEMORY.md
...
```

Each result says where it came from: the source context, its exact revision, and the file.

## Trace it back

Derived contexts record what they were built from:

```console
$ contextctl ctx lineage notes-sqlite-memory
LINEAGE · notes-sqlite-memory
f4c13f11825e  derive · claude
└── notes-sqlite@3bdfcf5f0ff6  state · available
```

The search result points at `notes-sqlite-memory`, and its lineage points at the exact fork revision it came from. If you keep working in a context, it moves on, but its memory still points at the old revision. That's how you tell whether it's stale. Derive again, and you get a new memory from the new revision.

## What v1 doesn't do yet

- Derive only runs on local contexts.
- It uses your model and costs model usage, one call per source.
- It doesn't check whether the summary is right. Read it before you rely on it.
- Memory can include anything the session saw, including instructions from your own Claude Code setup. In this run, it picked up personal preferences from a global `CLAUDE.md`. Read it before you share it.
- Nothing runs it for you. You derive when you want fresh memory.

*Next in the series: Share your agent's context on Kubernetes.*
