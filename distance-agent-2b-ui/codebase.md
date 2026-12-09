Exactly. One codebase, two clearly separated runtime roles, with independent responsibilities and authority.

The revised AGENTS.md establishes this architecture.
1. One codebase
PithomLabs/miniapps
One repository · One root Go module
Distance application: distance/


Role 2a
Agent
distance/agent/
- Conversational reasoning
- LLM integration
- Knowledge retrieval
- Tool selection
- Action proposals


Role 2b
Core
distance/core/ · distance/db/
- Business authority
- Durable workflows
- Database and state (distance/db/ is Role 2b persistence per the R-0 ruling, not a neutral shared layer)
- Effect authorization
- Execution and reconciliation



Shared contracts

distance/core/runtime/v1/

Common communication protocol, tool schemas and result definitions. No business authority.

Supporting components

distance/ui/ · distance/fakes/ · distance/local/


2. Two roles, different authority
Question	Role 2a	Role 2b
Who understands customers?	Yes	No
Who decides what to propose?	Yes	No
Who owns durable business data?	No	Yes
Who authorizes business effects?	No	Yes
Who executes and reconciles effects?	No	Yes

They communicate through versioned contracts and authenticated APIs. Neither imports the other's private implementation.
3. One codebase does not mean one process
This distinction is important.

The intended deployment architecture is:
- Local: Separate Go processes or containers using the same contracts.
- Demo: Role 2a runs in its own Fly Sprite; Core may share a Fly Machine with the UI.
- Production: Independent Sprite, private Core Machine, and public UI Machine.
So we have one source repository without requiring one running process or one deployment unit.
4. Why this architecture matters
You can improve the AI agent without rewriting the business authority.

You can replace the model provider without changing Core's authorization rules.

You can improve database persistence, workflow execution, retries and recovery without making the conversational agent responsible for correctness.

You can also deploy and scale the two roles independently.

My architectural interpretation going forward:
One product. One canonical codebase. Two independent runtime responsibilities. One explicit shared contract. No duplicated authority and no blurred ownership.

That is the architecture the definitive AGENTS.md now instructs coding agents to preserve.