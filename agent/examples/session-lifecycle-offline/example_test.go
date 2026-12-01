package main

import "fmt"

func Example() {
	if err := run(); err != nil {
		fmt.Println(err)
	}
	// Output:
	// codex image_input=true approval_request=true
	// codex open=codex-session
	// codex start_or_steer=codex-submission
	// codex event=user.message text="Explain the change"
	// codex interaction=codex/interaction-1 tool=codex-tool
	// codex answer=codex/interaction-1
	// codex event=session.interaction_closed outcome=answered
	// codex event=agent.message text="Offline reply for codex"
	// codex close=ok
	// codex resume=codex-session
	// codex stop=ok
	// claude image_input=true approval_request=true
	// claude open=claude-session
	// claude start_or_steer=claude-submission
	// claude event=user.message text="Explain the change"
	// claude interaction=claude/interaction-1 tool=claude-tool
	// claude answer=claude/interaction-1
	// claude event=session.interaction_closed outcome=answered
	// claude event=agent.message text="Offline reply for claude"
	// claude close=ok
	// claude resume=claude-session
	// claude stop=ok
	// codex and claude adapters implement agent.Core
}
