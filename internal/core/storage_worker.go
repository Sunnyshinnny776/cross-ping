package core

import (
	"context"
	"time"
)

// StartAttachmentMaintenance shares the persisted maintenance schedule with other
// workers. Each existing long-lived process checks when due; cleanup and possible
// Codex wakes run outside its message/transport loop.
func StartAttachmentMaintenance(parent context.Context, diagnostics func(error)) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		runStorageChecks(ctx, ticker.C, diagnostics)
	}()
	return func() {
		cancel()
		<-done
	}
}

func runStorageChecks(ctx context.Context, ticks <-chan time.Time, diagnostics func(error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case at, ok := <-ticks:
			if !ok {
				return
			}
			if _, err := MaintainAttachments(ctx, at.UnixMilli(), "", false); err != nil && ctx.Err() == nil {
				diagnostics(err)
			}
		}
	}
}
