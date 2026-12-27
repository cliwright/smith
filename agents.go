package smith

import _ "embed"

// agentGuide is the agent-facing onboarding text printed by `smith agents`.
// It lives in its own file so it reads like documentation. Keep it stable:
// explain the model and non-interactive rules here, and leave flag details
// to --help and embedded docs so this text does not drift.

//go:embed agents.txt
var agentGuide string

// AgentGuide returns the agent-facing onboarding text for smith.
func AgentGuide() string {
	return agentGuide
}
