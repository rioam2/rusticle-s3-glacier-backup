package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

// A test can't make a dead mount, so this stands in for one.
func TestADeadMountHoldsUpNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dead := make(chan struct{})
		defer close(dead)
		hang := func() error { <-dead; return nil }
		began := time.Now()
		if err := within(t.Context(), folderWait, hang); err != errNoAnswer || time.Since(began) != time.Minute {
			t.Errorf("%v after %v, want no answer after a minute", err, time.Since(began))
		}
		ctx, stop := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, stop)
		if err := within(ctx, folderWait, hang); err != context.Canceled {
			t.Errorf("%v, want it to end when Rusticle stops or the user cancels", err)
		}
	})
}
