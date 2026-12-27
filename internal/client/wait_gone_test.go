package client

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestWaitGoneEndsOnNotFound(t *testing.T) {
	err := waitGone(context.Background(), "storage pool x", "failed", func(context.Context) (string, *string, error) {
		return "", nil, &APIError{StatusCode: http.StatusNotFound, Detail: "Pool not found"}
	})
	if err != nil {
		t.Fatalf("a pool that is gone is a finished delete, got %v", err)
	}
}

func TestWaitGoneReportsAFailedDelete(t *testing.T) {
	msg := "Delete failed: the host is offline"
	err := waitGone(context.Background(), "storage pool x", "failed", func(context.Context) (string, *string, error) {
		return "failed", &msg, nil
	})
	if err == nil || !strings.Contains(err.Error(), msg) {
		t.Fatalf("the reason must reach the user, got %v", err)
	}
}
