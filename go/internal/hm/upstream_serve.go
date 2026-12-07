package hm

// The far end of upstream filing (docs/option-b-runner.md#filing-upstream): `hivemill upstream serve` is the forced
// command of the filing runner's ssh key, so the key does what `upstream add|status` sends and nothing else.

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"factory/go/internal/shlex"
)

// UpstreamServePATH is the PATH upstreamCommand's script sets.
func UpstreamServePATH() string { return os.ExpandEnv(remotePATH) }

// UpstreamServeArgs returns the hivemill arguments of command, an SSH_ORIGINAL_COMMAND for the factory home home.
// Nothing runs it: command must be byte for byte what upstreamCommand builds for those arguments, so it has no second
// statement, expansion or redirect. Errors are one line and do not repeat the command.
func UpstreamServeArgs(command, home string) ([]string, error) {
	refuse := func(why string) ([]string, error) { return nil, fmt.Errorf("%w: upstream serve: %s", ErrRefused, why) }
	if command == "" {
		return refuse("no command (this key only files and shows tasks)")
	}
	const form = "not the command `hivemill upstream add|status` sends to this factory home"
	words, err := shlex.Split(command)
	if err != nil || len(words) != 3 {
		return refuse(form)
	}
	_, rest, found := strings.Cut(words[2], upstreamHead(home))
	args, err := shlex.Split(rest)
	if !found || err != nil || upstreamCommand(home, args) != command {
		return refuse(form)
	}
	if len(args) == 3 && args[0] == "task" && args[1] == "show" && upstreamTaskRe.MatchString(args[2]) {
		return args, nil
	}
	if !isUpstreamAdd(args) {
		return refuse("only `task show T-NNNN` and the `task add` of `upstream add` are served")
	}
	return args, nil
}

// isUpstreamAdd: args are what upstreamAddArgs builds. Any other `task add` flag is refused: --spec-file of a path
// would read a file of this machine into a task the key can then show.
func isUpstreamAdd(args []string) bool {
	if len(args) < 7 {
		return false
	}
	val := func(i int, flag string) string {
		v, _ := strings.CutPrefix(args[i], flag)
		return v
	}
	goal, title, from := val(2, "--goal="), val(3, "--title="), val(6, "--upstream-from=")
	priority := -1
	if len(args) == 8 {
		n, err := strconv.Atoi(val(7, "--priority="))
		if err != nil || n < 0 {
			return false
		}
		priority = n
	}
	// an empty --upstream-from would file into a goal that is not active
	return upstreamGoalRe.MatchString(goal) && strings.TrimSpace(title) != "" && !strings.ContainsAny(title, "\r\n") &&
		from != "" && slices.Equal(args, upstreamAddArgs(goal, title, val(5, "--acceptance="), from, priority))
}
