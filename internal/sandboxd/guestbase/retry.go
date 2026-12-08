package guestbase

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// pullRetryDelays are the waits before each further attempt of a registry
// request that failed in a way another attempt can mend. Refs: MGIT-145
var pullRetryDelays = []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}

// passingError marks a failure another attempt can mend: the connection, a
// server error, a rate limit, or bytes that did not arrive whole and right. A
// refusal such as 404 or 403 is not one.
type passingError struct{ err error }

func (e *passingError) Error() string { return e.err.Error() }
func (e *passingError) Unwrap() error { return e.err }

func passing(err error) error { return &passingError{err: err} }

// statusError is the error for an answer that was not 200.
func statusError(err error, status int) error {
	if status >= http.StatusInternalServerError || status == http.StatusTooManyRequests {
		return passing(err)
	}
	return err
}

// retrying runs attempt until it succeeds, fails for good, or has failed once
// more than there are waits. Every retry is reported. attempt must start from
// nothing each time: what an earlier one left is not trusted. Refs: MGIT-145
func (c *client) retrying(ctx context.Context, what string, attempt func() error) error {
	for done := 1; ; done++ {
		err := attempt()
		var again *passingError
		if err == nil || !errors.As(err, &again) || ctx.Err() != nil {
			return err
		}
		if done > len(pullRetryDelays) {
			return fmt.Errorf("guest base: %s: gave up after %d attempts, which reads as a registry or network outage: %w",
				what, done, err)
		}
		wait := pullRetryDelays[done-1]
		c.reportf("%s failed (attempt %d of %d): %v; trying again in %s",
			what, done, len(pullRetryDelays)+1, err, wait)
		select {
		case <-ctx.Done():
			return fmt.Errorf("guest base: %s: %w while waiting to try again; the last failure: %w", what, ctx.Err(), err)
		case <-time.After(wait):
		}
	}
}
