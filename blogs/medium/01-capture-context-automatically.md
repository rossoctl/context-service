# See what your coding agent remembers

*Part 1 of 7 in the Context Service series.*

*For developers who use Claude Code, Codex, OpenCode, or Pi. Runs on your laptop. No cluster, no account.*

Ask Claude Code to fix a bug, and it reads files, runs commands, and decides things. All of that lands in a folder on your laptop, as session files under `~/.claude/projects`. That folder is your agent's working context: what you asked, what it saw, and why it did what it did.

Most people never look at it, and it has no history. Overwrite it, switch laptops, or start a new session, and it's gone.

[Context Service](https://github.com/rossoctl/context-service) gives that context a name, a history, and a place to live outside any one tool. This series builds up one capability per post, on your laptop first. This post covers the first two: capture the context automatically, and look inside it.

## The example

Every post in the series follows one small project, `agent-notes`, a command-line notes app. Use any project of your own if you like. The commands are the same.

In this post you'll ask Claude to add a search command. In the next one, Claude moves the notes index to SQLite in a fork, while the original keeps going.

## What you need

Claude Code and `jq`. Codex, OpenCode, and Pi work too. Install `contextctl`:

```console
$ curl -fsSL https://raw.githubusercontent.com/rossoctl/context-service/main/install.sh | sh
```

It goes in `~/.local/bin`, so make sure that's on your `PATH`.

## Create a context and attach it

A context is a named folder that Context Service manages. Create one for the project, then attach it to Claude Code:

```console
$ cd ~/projects/agent-notes
$ contextctl ctx create agent-notes --type state --backend filesystem
agent-notes  ready · state · filesystem
└── path  /Users/you/.contexts/agent-notes
$ contextctl ctx attach agent-notes --harness claude
Attached agent-notes to Claude in /Users/you/projects/agent-notes
State will be captured automatically after completed responses.
Next: claude
```

`--type state` means this context holds live session state. Later posts add other types. `--backend filesystem` keeps it on your laptop, in `~/.contexts`, with owner-only permissions.

`attach` adds two hooks to the project's `.claude/settings.local.json`, so Claude Code calls `contextctl` after each response and when a session ends. Your other settings stay put. OpenCode uses a plugin and Pi an extension instead of hooks.

## Work normally

```console
$ claude
```

Ask for something real: "Add a search command to the notes CLI. Match titles and bodies, case-insensitive." When Claude finishes, ask a follow-up, such as "Print the matching line number too."

You don't run anything else. Each finished response is captured.

## See the history

```console
$ contextctl ctx revisions agent-notes
REVISIONS (4)
41535d78444c  capture · claude · 2026-12-15T20:29:34Z · current
99a45c8bc38f  capture · claude · 2026-12-15T20:29:34Z
4205b2894dce  capture · claude · 2026-12-15T20:28:57Z
384104fa9ae4  capture · claude · 2026-12-15T20:28:57Z
```

Claude Code calls the hook when a response finishes and again when a session ends, and each call that finds something new records a revision. This run used one `claude -p` session per prompt, so each prompt shows up twice. The columns are the operation, who ran it, and the time in UTC.

The ID is a hash of the captured files, so the same content always gets the same ID. If a response changes nothing, no new revision appears.

## Look inside

A context is plain files:

```console
$ find ~/.contexts/agent-notes -name '*.jsonl'
/Users/you/.contexts/agent-notes/harnesses/claude/project/a0501164-b13d-49a5-9948-7b80e599a433.jsonl
```

That's a copy of Claude's session file. Each line is one event: your prompt, a tool call, a tool result, or Claude's reply. This small function prints just the conversation:

```console
$ thread() { jq -r 'select(.type == "user" or .type == "assistant") | .type + ": " + (.message.content | if type == "string" then . else (.[0].text // empty) end)' ~/.contexts/$1/harnesses/claude/project/*.jsonl; }
$ thread agent-notes
user: Add a search command to the notes CLI. Match titles and bodies, case-insensitive.
assistant: I added `notes search <query>`. It looks in each note's title and body and ignores case. All 4 tests pass, including 2 new ones for search.
...
- **Case matching**: it uses Python's `casefold()`, so accented letters like "CAFÉ" match "Café" (tested), and "STRASSE" should match "Straße".
...
user: Print the matching line number too.
assistant: Search results now show line numbers, with one row per matching line, like `grep`. All 5 tests pass.
...
```

That's from a real run, trimmed. Claude's replies are longer than this.

The tool calls are in the file too, along with every file Claude read and every command it ran. The function skips them. Those make up most of the file: this two-prompt session is already about 430 KiB. Try `jq . FILE | less` to see everything.

## What v1 doesn't do yet

v1 captures everything in the project's Claude folder: every session, every tool result, and anything you pasted. There's no filter and no redaction yet. Treat the context like the session history it is.

The context lives on one laptop. Post 3 moves it to another machine.

*Next in the series: Fork and roll back your agent's context.*
