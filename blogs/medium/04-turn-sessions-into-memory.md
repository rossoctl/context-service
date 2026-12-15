# Turn your agent's sessions into memory

*Part 4 of 7 in the Context Service series.*

*For developers who use Claude Code or Codex. Runs locally, no cluster needed. Each derive step makes one model call.*

<!-- TODO(#76, PR #78): flags and the trimming paragraph match PR #78. Regenerate every sample output from a real run once it merges. -->

Two contexts now hold the project's story. `agent-notes` has the search command and the tags. `notes-sqlite`, the fork you shelved in post 2, has the SQLite attempt that broke emoji titles. Both hold that story as raw session files: prompts, tool calls, and file reads.

The next agent that works on this project doesn't need every line. It needs what was learned: SQLite was tried, it broke emoji titles, and the JSON index stayed. This post turns the sessions into that.

## Derive memory

Memory is a short, durable summary of what happened and why. `derive memory` builds it from one captured context. Run it on both:

```console
$ cd ~/projects/agent-notes
$ contextctl ctx derive memory agent-notes --agent claude
Input: normalized, 3.1 KiB sent from 1 file (1.4 MiB before normalization)
Generated agent-notes-memory from agent-notes@8c1f2e9a7d34
Memory: /Users/you/.contexts/agent-notes-memory/memory/MEMORY.md
Generator: claude
$ contextctl ctx derive memory notes-sqlite --agent claude
Input: normalized, 2.4 KiB sent from 1 file (980 KiB before normalization)
Generated notes-sqlite-memory from notes-sqlite@709b3ac74469
Memory: /Users/you/.contexts/notes-sqlite-memory/memory/MEMORY.md
Generator: claude
```

It runs your own `claude` CLI once, non-interactively, in an empty temporary folder. `--agent codex` uses Codex instead. Those are the only two for now. The source context isn't changed.

Before it calls the model, it trims the sessions down to the conversation. Your prompts and Claude's replies are kept. Tool calls and their output, such as every file Claude read, are cut to their first and last few hundred bytes. Thinking is dropped. The `Input:` line says how much was sent.

To send everything as captured, add `--raw`. To derive from some sessions only, add `--session ID` for each one.

## Read it

Each memory is a Markdown file:

```console
$ cat ~/.contexts/notes-sqlite-memory/memory/MEMORY.md
# notes-sqlite memory

## What was tried
- Moved the notes index from a JSON file to SQLite. Search got faster.

## What went wrong
- Notes with emoji in the title broke the importer. 4 tests failed.

## Open questions
- Revisit SQLite once the importer handles non-ASCII titles.
```

Your output will differ. It's a model's summary, and the post shows one run.

In post 2, the reason SQLite was dropped lived in a session file of a fork nobody would open again. Now it's a few lines anyone can read.

## Derive knowledge

Memory is one summary per context. Knowledge splits what was learned into separate records you can search, across several contexts. Build it from both memories:

```console
$ contextctl ctx derive knowledge --from agent-notes-memory --from notes-sqlite-memory --name agent-notes-knowledge
Generated agent-notes-knowledge from 2 contexts
Records: 7 (0 reused)
Knowledge: /Users/you/.contexts/agent-notes-knowledge/knowledge
```

That makes one model call per source. Run it again after more work, and records from sources that haven't changed are reused.

## Search it

```console
$ contextctl ctx search agent-notes-knowledge "sqlite"

RESULTS (1)
1. SQLite index dropped
   A SQLite index was tried in a fork and dropped because notes with emoji titles broke the importer.
   source  notes-sqlite-memory@3d9a61c0b2e4 · memory/MEMORY.md
```

Each result says where it came from: the source context, its exact revision, and the file.

## Trace it back

Derived contexts record what they were built from:

```console
$ contextctl ctx lineage notes-sqlite-memory
LINEAGE · notes-sqlite-memory
3d9a61c0b2e4  derive · claude
└── notes-sqlite@709b3ac74469  state · available
```

The search result points at `notes-sqlite-memory`, and its lineage points at the exact fork revision it came from. If you keep working in a context, it moves on, but its memory still points at the old revision. That's how you tell whether it's stale. Derive again, and you get a new memory from the new revision.

## What v1 doesn't do yet

- Derive only runs on local contexts.
- It uses your model and costs model usage, one call per source.
- It doesn't check whether the summary is right. Read it before you rely on it.
- Nothing runs it for you. You derive when you want fresh memory.

*Next in the series: Share your agent's context on Kubernetes.*
