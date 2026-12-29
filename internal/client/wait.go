package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// WaitState is returned by a WaitFor poll function.
type WaitState struct {
	// Done ends the wait successfully.
	Done bool
	// Status is the current object status, used in timeout error messages.
	Status string
}

// waitMisses is how many polls in a row may get no proper answer before a wait
// gives up. Each poll has tried several times itself.
const waitMisses = 5

// noAnswer: the request did not get through, or the API was not able to answer.
// It says nothing about the object that is waited for.
func noAnswer(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode >= 500 || apiErr.StatusCode == http.StatusTooManyRequests
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

// WaitFor polls until poll reports Done, the context is canceled, or timeout
// elapses. A few polls without an answer do not end it. Async resources (server provisioning, VM builds, volume attach,
// database creation) share this instead of hand-rolling loops.
func WaitFor(ctx context.Context, timeout, interval time.Duration, what string, poll func(ctx context.Context) (WaitState, error)) error {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last WaitState
	misses := 0
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("waiting for %s (last status: %q): %w", what, last.Status, err)
		}
		state, err := poll(ctx)
		if ctx.Err() != nil {
			return fmt.Errorf("waiting for %s (last status: %q): %w", what, state.Status, ctx.Err())
		}
		if err != nil {
			if misses++; misses > waitMisses || !noAnswer(err) {
				return err
			}
		} else {
			if state.Done {
				return nil
			}
			misses, last = 0, state
		}
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// deleteTimeout bounds the wait for a host-side storage job.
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
