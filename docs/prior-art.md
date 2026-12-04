# Prior art

Each part of memcore already exists somewhere:

| Part | Done by |
| --- | --- |
| Markdown with history: the documents are the present, their versions the past | DiffMem<sup>[1](#sources)</sup>; Letta's context repositories<sup>[2](#sources)</sup> |
| Hierarchy | MemPalace<sup>[4](#sources)</sup>; Letta<sup>[2](#sources)</sup> |
| One memory across agents and projects | RemAgent<sup>[3](#sources)</sup> |

memcore keeps this history in its own store, and the other tools keep theirs in git. memcore also does four things that none of them do:
- **Agents act, and you verify.** Changes take effect at once, as they do in other tools. A skill, a script and a conventions file also wait for your accept. In other tools, nothing waits for review.
- **The hierarchy is yours, not one agent's.** It spans every project and every agent.
- **Corrections are the main input.**
- **Memory and working documents share one tree.** Plans, notes, conventions, skills and scripts follow the same placement rule as memories.

## Sources

1. DiffMem <https://jimmysong.io/ai/diffmem>
2. Letta, context repositories <https://www.letta.com/blog/context-repositories>
3. RemAgent <https://pypi.org/project/remagent/>
4. MemPalace <https://github.com/mempalace/mempalace>
