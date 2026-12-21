package ansible

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestHeartbeat(t *testing.T) {
	for _, tt := range []struct {
		name             string
		alive, requested bool
		err, want        error
	}{
		{"cancel", true, true, nil, context.Canceled},
		{"taken over", false, false, nil, errLeaseLost},
		{"disconnected", false, false, errors.New("offline"), errLeaseLost},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				start := time.Now()
				go heartbeat(ctx, 1, cancel, start, func(context.Context) (bool, bool, error) {
					return tt.alive, tt.requested, tt.err
				})
				<-ctx.Done()
				if !errors.Is(context.Cause(ctx), tt.want) {
					t.Fatalf("unexpected stop cause: %v", context.Cause(ctx))
				}
				want := heartbeatInterval
				if tt.err != nil {
					want = leaseSafetyLimit
				}
				if got := time.Since(start); got != want {
					t.Fatalf("worker stopped after %s, want %s", got, want)
				}
			})
		})
	}
}

func TestHeartbeatRecoversAndStopsDuringBlockedRenewal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		start := time.Now()
		go heartbeat(ctx, 2, cancel, start, func(c context.Context) (bool, bool, error) {
			age := time.Since(start)
			if age < 10*time.Second {
				return false, false, errors.New("transient")
			}
			if age <= 40*time.Second {
				return true, false, nil
			}
			<-c.Done()
			return false, false, c.Err()
		})
		<-ctx.Done()
		if !errors.Is(context.Cause(ctx), errLeaseLost) || time.Since(start) != 40*time.Second+leaseSafetyLimit {
			t.Fatalf("unexpected stop after %s: %v", time.Since(start), context.Cause(ctx))
		}
	})
}
