// Package turn is the agent-side (Role 2a) bounded turn loop: drain
// one run, verify its pinned knowledge, replay open checkpointed
// turns, then run model→validate→checkpoint→tools→record→report
// until done, stopped, fenced, or failed. All bounds (turns, tool
// calls, claimed tokens, wall time) are loop-owned and enforced
// regardless of model output: policies are immutable to the model
// (no model bytes ever branch into configuration, and no tool can
// change pins or limits). Stateless: the loop holds no disk state
// (proven by audit) and recovers across kill-9 by replaying Core's
// checkpoint with recorded attempt keys — model replays never mint
// fresh effects (same tool-call identities converge).
package turn
