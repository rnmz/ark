package service

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// BackgroundLeaderLockKey is the PostgreSQL advisory lock key used to elect a
// single master instance for background health and repair loops.
const BackgroundLeaderLockKey int64 = 0x61726b5f6c6f636b // "ark_lock"

// RunLeaderLoops participates in leader election and runs health and repair
// loops only while this instance holds the advisory lock. Other instances wait
// and take over if the leader's database session disappears.
func (s *Service) RunLeaderLoops(ctx context.Context, healthInterval, repairInterval, retryInterval time.Duration) {
	if retryInterval <= 0 {
		retryInterval = 10 * time.Second
	}
	for {
		lock, acquired, err := s.repo.TryAcquireLeader(ctx, BackgroundLeaderLockKey)
		if err != nil {
			slog.Warn("[Service] leader election failed", "error", err)
		} else if acquired {
			slog.Info("[Service] acquired background leader lock")
			runCtx, cancel := context.WithCancel(ctx)
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				s.RunHealthLoop(runCtx, healthInterval)
			}()
			go func() {
				defer wg.Done()
				s.RunRepairLoop(runCtx, repairInterval)
			}()
			<-ctx.Done()
			cancel()
			wg.Wait()

			releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := lock.Release(releaseCtx); err != nil {
				slog.Warn("[Service] release leader lock failed", "error", err)
			}
			releaseCancel()
			return
		}

		timer := time.NewTimer(retryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
