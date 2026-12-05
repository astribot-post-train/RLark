package raylauncher

import (
	"context"
	"os"
)

// runWithoutRay runs a Task without a Ray role (its Job has no head): it joins no cluster, so its image need not
// have Ray. Its run script follows prepare, and the launcher then stays up as a head's does, except in a Pod of a
// Kubernetes Job (a run-once Task), which ends with its script.
func runWithoutRay(ctx context.Context, config Config) error {
	if script := os.Getenv("RLARK_RUN_SCRIPT"); script != "" {
		if err := commandRunner(ctx, config.BashBinary, "-c", script); err != nil {
			return preserveExit("run script", err)
		}
	}
	if _, runsOnce := os.LookupEnv(completionIndex); runsOnce {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

// completionIndex is the environment variable in which Kubernetes tells a Pod of an indexed Job its index.
const completionIndex = "JOB_COMPLETION_INDEX"

// ordinalName ends in the instance's number: a Job's Pod name ends in random characters instead.
func ordinalName() string {
	if index, runsOnce := os.LookupEnv(completionIndex); runsOnce {
		return "-" + index
	}
	return os.Getenv("POD_NAME")
}
