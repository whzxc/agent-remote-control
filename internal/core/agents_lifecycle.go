package core

import (
	"math"

	"github.com/whzxc/agent-remote-control/internal/platform"
)

func agentTurnKey(task object) turnKey {
	return turnKey{text(task, "agent"), text(task, "taskId"), text(task, "turnId")}
}

func readAgentTurn(task object) turnTransition {
	return turnSnapshot(agentTurnKey(task), text(task, "status"), task["_turnLifecycle"])
}

func applyAgentTurn(task object, evidence turnEvidence) {
	turn := readAgentTurn(task).advance(evidence)
	task["status"], task["_turnLifecycle"] = turn.projection(), turn.checkpoint()
}

func observeAgentOwner(task object, status string) {
	state := turnActive
	if status == "waiting-permission" {
		state = turnAwaitingInteraction
	}
	applyAgentOwner(task, state)
}

func observeAgentLoss(task object) {
	applyAgentOwner(task, turnUnavailable)
}

func applyAgentOwner(task object, state turnOwnerState) {
	turn := readAgentTurn(task)
	revision := turn.owner.revision
	if revision < math.MaxUint64 {
		revision++
	}
	applyAgentTurn(task, turnEvidence{key: agentTurnKey(task), owner: turnOwner{revision, state}})
}

func agentTurnTerminal(task object) bool {
	_, terminal := readAgentTurn(task).terminal()
	return terminal
}

func agentTurnReady(task object) bool {
	return task["status"] == "idle" || agentTurnTerminal(task)
}

func agentTurnActive(task object) bool {
	state, _ := readAgentTurn(task).wait()
	return state == waitRunning || state == waitInteraction
}

func agentTurnObservation(task object) object {
	turn := readAgentTurn(task)
	state, reason := turn.wait()
	return object{"agent": task["agent"], "taskId": task["taskId"], "turnId": task["turnId"],
		"state": string(state), "reason": reason, "recordedStatus": task["status"], "_turnLifecycle": turn.checkpoint(),
		"title": task["title"], "finalResponse": task["output"], "error": task["error"]}
}

func agentTaskProcessAlive(hostRegistry *nativeAgentHost, task object) bool {
	if task == nil {
		return false
	}
	if task["processState"] == "stopped" || task["processState"] == "exited" {
		return false
	}
	if task["runtimeSource"] == antigravityDesktopProtocol {
		return true
	}
	taskID := text(task, "taskId")
	if hostRegistry == nil {
		hostRegistry = activeNativeAgentHost.Load()
	}
	if hostRegistry != nil && taskID != "" {
		if p := hostRegistry.process(taskID); p != nil {
			p.mu.Lock()
			host := p.host
			child := p.child
			done := p.done
			procSession := text(p.task, "processSession")
			p.mu.Unlock()
			if procSession != "" && text(task, "processSession") != "" && procSession != text(task, "processSession") {
				return false
			}
			if host != nil {
				return host.alive()
			}
			if child != nil {
				select {
				case <-done:
					return false
				default:
					if child.Process != nil {
						return platform.ProcessStart(child.Process.Pid) != ""
					}
					return true
				}
			}
			select {
			case <-done:
				return false
			default:
				return true
			}
		}
	}
	if host := obj(task["taskHost"]); host != nil {
		return taskHostIdentity(host, "hostPid", "hostStart") != 0
	}
	return false
}

func agentTurnRuntimeWithHost(hostRegistry *nativeAgentHost, task object) string {
	if !agentTaskProcessAlive(hostRegistry, task) {
		return "unknown"
	}
	state, _ := readAgentTurn(task).wait()
	switch {
	case state == waitRunning:
		return "active"
	case state == waitInteraction:
		return "waiting"
	case state.terminal(), task["status"] == "idle":
		return "idle"
	default:
		return "unknown"
	}
}

func agentTurnRuntime(task object) string {
	return agentTurnRuntimeWithHost(nil, task)
}
