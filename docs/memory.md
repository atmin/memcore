# A memory

A memory is one document that holds one fact. It takes effect at once, with no accept. It lives at `memories/<name>.md` at its level, or in a topic folder inside `memories/` (see [Layout](layout.md)). Its frontmatter has four keys:
- `name`: the topic, in lower case with hyphens. A name is unique in the store, so a `[[name]]` link is never ambiguous.
- `description`: one line of 25 words at most that says when to read the memory. It is the memory's line in the index. memcore writes it in double quotes, so a colon inside it stays one value for any YAML reader.
- `type`: `user`, `feedback`, `project` or `reference`.
- `sessions`: the sessions the fact came from, each as `<agent>:<id>`. memcore fills it from the agent's environment: for Codex, from `CODEX_THREAD_ID`, and for Claude Code, from `CLAUDE_CODE_SESSION_ID`. Claude Code runs `codex exec`, and Codex passes the environment of its parent on. So when both variables are set, Codex is the caller, and its session counts. memcore ignores sessions in the input, so the input may leave them out. The list stays empty, as `sessions: []`, when no agent sets an id.

memcore reads the frontmatter with a small parser of its own, so it needs no YAML library. It reads input leniently and writes it canonically:
- It reads `key: value` lines, a block list and a flow list, such as `[a, b]`.
- A value is plain, in single quotes, or in double quotes with the escapes of YAML.
- A plain value may hold `: ` or ` #`, which strict YAML forbids.
- memcore writes a value plain only when strict YAML reads it back the same, and in double quotes otherwise.

memcore refuses any other YAML, such as a nested map. `memcore help remember` prints a minimal valid memory.

The store keeps a memory as versions, and the head is the version in force. A change is a new version, and `revise` writes it. No version is a commit, and nothing is pushed. A fact that no longer holds goes through `forget`, and `history` still lists its versions.

The body states the fact. A feedback memory ends with **Why:** and **How to apply:**. A memory links to another memory with `[[name]]`.

For example, a feedback memory looks like this:

```markdown
---
name: tests-before-code
description: "Read before you write code: the tests of a step come before its code."
type: feedback
sessions:
  - claude:d4d1d99a-9439-4b7d-ae7a-25f063f909c9
---

Write the tests of a step before its code.

**Why:** A test written after the code proves what the code does, not what it should do.
**How to apply:** Name the tests in the plan, and write them in the step with their code.
```
