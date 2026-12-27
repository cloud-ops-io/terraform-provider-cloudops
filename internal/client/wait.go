package client

import (
	"context"
	"fmt"
	"time"
)

// WaitState is returned by a WaitFor poll function.
type WaitState struct {
	// Done ends the wait successfully.
	Done bool
	// Status is the current object status, used in timeout error messages.
	Status string
}

// WaitFor polls until poll reports Done, the context is canceled, or timeout
// elapses. Async resources (server provisioning, VM builds, volume attach,
// database creation) share this instead of hand-rolling loops.
func WaitFor(ctx context.Context, timeout, interval time.Duration, what string, poll func(ctx context.Context) (WaitState, error)) error {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last WaitState
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("waiting for %s (last status: %q): %w", what, last.Status, err)
		}
		state, err := poll(ctx)
		if ctx.Err() != nil {
			return fmt.Errorf("waiting for %s (last status: %q): %w", what, state.Status, ctx.Err())
		}
		if err != nil {
			return err
		}
		if state.Done {
			return nil
		}
		last = state
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// deleteTimeout bounds the wait for a host-side delete.
const deleteTimeout = 30 * time.Minute

// waitGone polls until get answers "not found". Storage deletes return 204 while
// the record stays, "deleting", until the host confirmed; one that failed keeps
// the record with status failedStatus and a message.
func waitGone(ctx context.Context, what, failedStatus string, get func(ctx context.Context) (status string, message *string, err error)) error {
	return WaitFor(ctx, deleteTimeout, 5*time.Second, what+" to be deleted",
		func(ctx context.Context) (WaitState, error) {
			status, message, err := get(ctx)
			if IsGone(err) {
				return WaitState{Done: true}, nil
			}
			if err != nil {
				return WaitState{}, err
			}
			if status == failedStatus {
				detail := "no reason was given"
				if message != nil {
					detail = *message
				}
				return WaitState{Status: status}, fmt.Errorf("%s was not deleted: %s", what, detail)
			}
			return WaitState{Status: status}, nil
		})
}
