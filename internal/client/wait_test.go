package client

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"
)

func TestWaitForToleratesAFewPollsWithoutAnswer(t *testing.T) {
	down := &APIError{StatusCode: 502}
	lost := &url.Error{Op: "Get", URL: "https://example.com", Err: errors.New("connection reset")}
	run := func(answers ...error) (int, error) {
		polls := 0
		return polls, WaitFor(context.Background(), time.Minute, time.Millisecond, "test",
			func(context.Context) (WaitState, error) {
				polls++
				if polls > len(answers) {
					return WaitState{Done: true}, nil
				}
				return WaitState{}, answers[polls-1]
			})
	}
	if _, err := run(down, lost, down, lost, down, nil, down, down, down); err != nil {
		t.Errorf("a few in a row must not end the wait: %v", err)
	}
	if _, err := run(down, down, down, down, down, down); !errors.Is(err, down) {
		t.Errorf("a lasting outage must end it: %v", err)
	}
	for _, final := range []error{&APIError{StatusCode: 404}, errors.New("provisioning failed")} {
		if _, err := run(final); !errors.Is(err, final) {
			t.Errorf("an answer must end it at once: %v", err)
		}
	}
}
