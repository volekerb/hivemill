package guard

import (
	"os"
	"strings"
)

// A lead's scope applies even in HQ mode and inside shell/git payloads.
type leadGoalBlock struct{}

func (*leadGoalBlock) Error() string {
	return "broad factory reads: leads may show only their own or their teams' goals"
}

func (a *Analyzer) leadGoalRead(name string, rest []string) error {
	if name != "factory" {
		return nil
	}
	// These valued CLI options can precede the action. Unknown options fail
	// closed on goal reads rather than letting an option's value hide `show`.
	var args []string
	unknown := false
	for i := 0; i < len(rest); i++ {
		x := rest[i]
		if strings.HasPrefix(x, "--") {
			key, _, inline := strings.Cut(x, "=")
			switch key {
			case "--org", "--note", "--title", "--priority", "--project", "--reason":
				if !inline {
					i++
				}
			default:
				unknown = true
			}
		} else {
			args = append(args, x)
		}
	}
	if len(args) == 0 || args[0] != "goal" {
		return nil
	}
	if unknown {
		return &leadGoalBlock{}
	}
	if len(args) < 2 || args[1] != "show" {
		return nil
	}
	if len(args) != 3 {
		return &leadGoalBlock{}
	}
	e, err := exportNeeded()
	if err != nil {
		return err
	}
	agent := os.Getenv("FACTORY_AGENT")
	if e == nil || e.LeadGoals == nil || agent == "" {
		return &leadGoalBlock{}
	}
	if e.AgentGoals[agent] == args[2] && args[2] != "" {
		return nil
	}
	for _, goal := range e.LeadGoals[agent] {
		if goal == args[2] {
			return nil
		}
	}
	return &leadGoalBlock{}
}
