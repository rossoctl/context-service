# Derived long-term memory

A `state` context preserves a harness's native session files. A `memory` context is a smaller,
harness-independent set of durable facts and decisions derived from that state.

```text
state context                         memory context
native transcripts  ── Claude ──▶    memory/MEMORY.md
tool and session data                 provenance in manifest.json
```

Generate memory without changing the source state:

```sh
contextctl ctx derive memory project-state --name project-memory --agent codex
contextctl ctx get project-memory --backend filesystem
```

The Claude or Codex generator runs as an independent, non-persistent agent process. It receives the readable text
captured under the source context's `harnesses/` directory, normalized as described below, and is instructed to retain stable facts,
preferences, decisions, workflows, and unresolved work while removing transient logs and secrets.
Captured content is treated as untrusted data, not as generator instructions.

## Generation input

All input is sent to the generator in one `claude --print` or `codex exec` call, so it has to fit in
the model's context window. Coding-agent sessions are mostly tool output, so by default the
transcripts are normalized first:

| Harness | Kept | Shortened to a head and tail with `[truncated N bytes]` | Dropped |
|---|---|---|---|
| Claude | user and assistant text, summaries | tool calls, tool results, attachments | thinking blocks, signatures, bookkeeping records, `tool-results/` files |
| Codex | user and assistant messages | function calls and outputs | reasoning, developer instructions, `event_msg` records |
| OpenCode, Pi, other JSON | the JSON structure | any string longer than 4 KiB | reasoning and thinking parts, signatures, encrypted content |

Each tool excerpt keeps about 512 bytes from each end. Files that are not JSON, such as notes or
`memory/MEMORY.md`, are sent unchanged, and binary files are never sent. The trade-off: a fact
that only appears in the middle of a long tool output is lost. Use `--raw` to send the captured
files unchanged.

Options:

- `--session ID` (memory only, repeatable): use only the named sessions. The ID is the transcript
  file name without its extension: the Claude session ID (its `subagents/` files are included), or
  the session ID that Codex, OpenCode, or Pi capture stored the file under.
- `--raw`: send captured files unchanged, including tool output and thinking.
- `--max-input BYTES` (default 2097152, 2 MiB): the most text that is sent, measured after
  normalization. Raising it does not split the work; everything still goes in one generator call.

The command prints what it sends, for example:

```text
Input: normalized, 3.6 KiB sent from 3 files (4.9 MiB before normalization)
```

When the input is still too large, the command fails before calling the generator and reports the
size, the largest files, and the options above:

```text
contextctl: raw input for demo is 9.7 MiB (10147839 bytes), over the generation limit of 2.0 MiB (2097152 bytes)
largest files:
     2.0 MiB  harnesses/claude/project/f3a90d12.jsonl
     2.0 MiB  harnesses/claude/project/f3a90d12/tool-results/r.txt
     1.6 MiB  harnesses/claude/project/b77e41c9.jsonl
     1.6 MiB  harnesses/claude/project/b77e41c9/tool-results/r.txt
     1.2 MiB  harnesses/claude/project/8d1c2f0a.jsonl
options:
  drop --raw to normalize transcripts (tool output is shortened, thinking is dropped)
  --session ID to derive from selected sessions only (repeatable)
  --max-input BYTES to raise the limit; all input is still sent in one generator call (9.7 MiB is roughly 2536959 tokens), which can exceed the model's context window
```

The input mode (`normalized/v1` or `raw`), the selected sessions, and the limit are recorded in the
derivation parameters and in the revision history. The version changes when the normalization rules
change, so a memory made with older rules is not reported as current.

## On-disk contract

```text
~/.contexts/project-memory/
├── manifest.json
└── memory/
    └── MEMORY.md
```

The manifest records the source context name and type, exact source revision, generation time, and
generator identity. `MEMORY.md` is ordinary Markdown so a person or agent can inspect and use it
without Context Service. Export, S3 sync, PVC sync, and automatic backup include derived memory.

If the named memory context already derives from the same source revision, input mode, and sessions, the command exits without
calling the generator again. A changed source requires a new memory context name; automatic memory
promotion and replacement policies are intentionally not implied.
