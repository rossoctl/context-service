# Hand off your agent's work to Moca

*Part 6 of 7 in the Context Service series.*

*For developers handing work from a local agent to remote sandboxes. The last section is for operators who run Moca for several users.*

`agent-notes` now has search, tags, a history, and memory. Say you want a review of every command in it, one task per command. Running them one after another ties up your laptop. Instead, your local agent can pack up the files the tasks need, send them to remote sandboxes, and bring the answers back.

[Moca](https://github.com/rossoctl/moca) is an open-source service that runs AI coding agents' work in sandboxes, away from where the agent runs. A skill is a packaged set of instructions Claude Code or Codex can follow. Moca's `moca-delegate-task` skill, shown at [KubeCon](https://www.youtube.com/watch?v=E6RopFvL8WA), teaches either one to hand work to Moca. Context Service carries the files.

This post runs the whole flow on a local kind cluster. A scripted model stands in for a real one, so you don't need an API key. The scripted model only knows a tiny demo repo, `greet`, so the commands below use that. With a real model, you'd pack `./agent-notes` the same way.

## What you need

Docker, kind, kubectl, jq, Go, and Node 22 or later.

## Start Moca and Context Service

```console
$ curl -fsSL https://raw.githubusercontent.com/rossoctl/moca/main/scripts/install-mocactl.sh | sh
$ git clone https://github.com/rossoctl/moca
$ cd moca
$ git submodule update --init
$ skills/moca-delegate-task/demo/setup.sh --build
```

The installer puts `mocactl` in `~/.local/bin`, so make sure that's on your `PATH`.

Setup takes about 10 minutes. It creates a kind cluster named `moca-demo`, deploys Moca with two shared sandboxes, deploys Context Service, and logs `mocactl` in with a demo-only token. Your own `mocactl` login stays put. It uses host ports 8080, 8081, and 8090, so run `make kind-down` first if post 5's cluster is still up.

Point this terminal at the demo:

```console
$ export DEMO=~/.local/state/moca-kind-demo
$ export XDG_CONFIG_HOME=$DEMO/config XDG_STATE_HOME=$DEMO/state PATH=$DEMO/bin:$PATH
$ export SH_CONTROL_PLANE_URL=http://127.0.0.1:8090 SH_HARNESS_URL=http://127.0.0.1:8080
```

## Pack the context

The demo repo has a bug. `./test.sh` fails until `greet("Ada")` returns `Hello, Ada!`.

```console
$ mkdir -p ~/projects && cp -R skills/moca-delegate-task/demo/example_repo ~/projects/greet
$ cd ~/projects
```

The skill tells the agent to pick the smallest folder the task needs, check it for secrets, and ask you before anything leaves your machine. Then it packs:

```console
$ mkdir .moca-delegate
$ contextctl ctx pack ./greet -o .moca-delegate/greet.context
Packed ./greet to .../projects/.moca-delegate/greet.context
Context: greet (type workspace)
Files: 2 (501 B)
Revision: a740bcb5d8250a76ca8e96c10ad92c1ad65b08b5a06988e55436f88f886eb179
```

## Upload it once

```console
$ mocactl workloads create --context .moca-delegate/greet.context
created workload wl-a57fc215; uploading 816 bytes
workload wl-a57fc215 is ready (revision a740bcb5d825, 2 files)
wl-a57fc215
```

The bundle goes to Context Service, which freezes that revision for the workload. Moca downloads the frozen revision and copies it into each sandbox that runs a task. It doesn't mount the context's volume. Every task starts from the same files.

A workload is Moca's unit of delegated work: one frozen context revision plus the tasks that run against it. Moca's [context workflows guide](https://github.com/rossoctl/moca/blob/main/docs/harness/concepts/context-workflows.md) covers its side.

## Fan out

![A local agent uploads one context revision, and Moca fans tasks out across a shared sandbox pool.](images/06-fan-out.png)

Each `spawn` starts one task and returns right away:

```console
$ mocactl spawn --kind prompt --workload wl-a57fc215 --tag review "MOCA-DEMO-READ. The repo is in your working directory, read-only. Run pwd and ls, try to append a line to src/greet.py, then run ./test.sh. Report each command's output and exit status."
spawned bb90faa4-52c0-41e6-a536-495f922a9ac9  (pid 61920)
bb90faa4-52c0-41e6-a536-495f922a9ac9
```

The `MOCA-DEMO-READ` marker is for the scripted model. With a real model, you'd write a plain prompt. Spawn that review twice more, then one task with a writable copy:

```console
$ mocactl spawn --kind prompt --workload wl-a57fc215 --writable --tag fix "MOCA-DEMO-FIX. ./test.sh fails. Fix src/greet.py so greet(\"Ada\") returns \"Hello, Ada!\", run ./test.sh again, and return a unified diff with the test output."
spawned f239359f-a32f-4afa-9087-f835b6c2c6d9  (pid 61929)
f239359f-a32f-4afa-9087-f835b6c2c6d9
```

Watch them finish. `mocactl` calls each task a subagent:

```console
$ mocactl subagents --tag review
SESSION                               TAG     LABEL  KIND    STATE  BUNDLE
bb90faa4-52c0-41e6-a536-495f922a9ac9  review  -      prompt  done   -
674d04f4-b966-478c-9a04-b2075b9176dc  review  -      prompt  done   -
0ec0e4ce-dd5e-41df-984b-bced69a18028  review  -      prompt  done   -
```

How many run at once depends on the operator's sandbox pool. This demo has two. A spawn that finds the pool full retries a few times, then shows `failed`, so keep the tasks in flight near the pool size.

## Collect the results

`mocactl get` saves each answer as a text file and prints it. Run it once per session ID:

```console
$ mocactl get bb90faa4-52c0-41e6-a536-495f922a9ac9 --out results/
status  responded
wrote   .../results/bb90faa4-52c0-41e6-a536-495f922a9ac9.text
...
$ cat results/bb90faa4-52c0-41e6-a536-495f922a9ac9.text
done-demo-read
cwd=/workspace/.moca-context/runs/bb90faa4-52c0-41e6-a536-495f922a9ac9
src
test.sh

555 test.sh
444 src/greet.py
write=refused

FAIL: greet("Ada") returned 'Hello Ada', want 'Hello, Ada!'
test-exit=1
```

The read-only task saw the files but couldn't change them. The fix task got its own copy:

```console
$ cat results/f239359f-a32f-4afa-9087-f835b6c2c6d9.text
done-demo-fix
...
PASS: greet("Ada") returned 'Hello, Ada!'
after-exit=0
...
-    return f"Hello {name}"
+    return f"Hello, {name}!"
```

That copy is gone when the task ends. Your local tree doesn't change. You get a diff to check, then apply it yourself with `patch -p1` from `~/projects/greet`.

## Clean up the workload

```console
$ mocactl workloads delete wl-a57fc215
deleted workload wl-a57fc215
$ rm -r .moca-delegate
$ mocactl workloads list
no workloads
```

Deleting the workload deletes its context in Context Service, too. If the agent skips that delete, `mocactl workloads list` will still show the leftover.

## Let your agent do it

Those are the exact commands the skill gives your agent. From your Moca clone, link the skill into Claude Code:

```console
$ cd /path/to/moca
$ mkdir -p ~/.claude/skills
$ ln -s "$PWD/skills/moca-delegate-task" ~/.claude/skills/moca-delegate-task
```

Then ask in plain words: "Use moca-delegate-task with ./repo as context. Review each package under packages/ for unchecked errors, one task per package." The skill tells the agent to split the work, run these commands, and check each answer before it uses it.

For a run with a real model, the [state-lab demo](https://github.com/rossoctl/state-lab/tree/main/docs/demos/subagents/moca-delegated) drives the skill from OpenCode: a read-only diagnose task, then a writable fix, with results collected after OpenCode has quit.

## Two users, separate sandboxes

Shared sandboxes aren't a boundary between users. When that matters, give the workload sandboxes of its own:

```sh
mocactl workloads create --context .moca-delegate/repo.context --sandboxes 2 --mount writable
```

Moca's provisioner creates the pods and a volume seeded from the frozen revision. The operator has to turn per-workload sandboxes on. Otherwise `create` fails with `400 workload_field_not_allowed`.

![Alice and Bob each get their own workload, sandboxes, and volume.](images/06-two-users.png)

A second demo, [`demo-two-users`](https://github.com/rossoctl/moca/tree/main/skills/moca-delegate-task/demo-two-users), runs Alice and Bob side by side and checks the walls between them. It uses its own cluster, `moca-two-users`, on ports 8180, 8181, and 8190, so it doesn't clash with the first demo. From your Moca clone, run `pnpm install` first. It may warn about ignored build scripts, which is harmless. Then:

```console
$ cd /path/to/moca
$ skills/moca-delegate-task/demo-two-users/setup.sh --build
$ skills/moca-delegate-task/demo-two-users/run.sh
...
PASS   3     Bob's GET of Alice's workload is 404 workload_not_found
PASS   3     Bob cannot run a task on Alice's workload
PASS   3     Bob cannot delete Alice's workload
...
PASS   5     no Context of the three workloads remains in Context Service -- none left
ALL PASSED
```

It runs 34 checks: who ran where, who could read and write what, and whether delete left anything behind.

## Limits

The skill is a preview. Each user gets five live workloads by default. Dedicated sandboxes are capped at two per workload and four per user unless the operator raises them.

Tear down each demo with its `setup.sh --delete`.

*Next in the series: Treat your agent's context as infrastructure.*
