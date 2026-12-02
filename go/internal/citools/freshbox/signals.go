package freshbox

import (
	"context"
	"os/signal"
	"syscall"
)

// RunInterruptible gives the command's trial a cancellation context for terminal
// and service interrupts. Keep handlers installed until the callback returns:
// the callback owns cleanup, which must survive further interrupts as well.
// This process-wide entry point is not intended for concurrent invocations.
func RunInterruptible(run func(context.Context) int) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return run(ctx)
}
