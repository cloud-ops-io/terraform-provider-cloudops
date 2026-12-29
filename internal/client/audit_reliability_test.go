package client

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAuditWaitDeadlinePassedToPoll(t *testing.T) {
	err := WaitFor(context.Background(), time.Millisecond, time.Millisecond, "audit", func(ctx context.Context) (WaitState, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("poll has no deadline")
		}
		<-ctx.Done()
		return WaitState{Done: true}, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got %v", err)
	}
}

func TestAuditWaitRejectsLateSuccess(t *testing.T) {
	err := WaitFor(context.Background(), time.Millisecond, time.Millisecond, "audit", func(ctx context.Context) (WaitState, error) {
		// Wait for the deadline itself: a sleep can end before the context's timer ran.
		<-ctx.Done()
		return WaitState{Done: true}, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("accepted late success: %v", err)
	}
}
