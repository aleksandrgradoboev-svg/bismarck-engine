package durable_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/chord"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/chord/delta"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/durable"
)

// Beyond pi, whose single thread has no such moment: a revision committed
// while the goroutine delivering the one before is about to end is still
// delivered, without waiting for another commit.
func TestCommittedStateDeliversARevisionThatArrivesAsDeliveryEnds(t *testing.T) {
	// The moment is short. Many states at once compete for the cores, which
	// makes it longer; time bounds the run.
	start := time.Now()
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			source, state := durable.NewCommittedState(map[string]any{"n": 0}, func() {}, func(err error) { t.Error(err) })
			defer state.Dispose()
			var seen atomic.Int64
			delivered := make(chan struct{}, 1)
			defer state.Subscribe(func(value map[string]any, _ context.Context, _ chord.ReplicatedStateDelivery) <-chan error {
				seen.Store(int64(value["n"].(int)))
				select {
				case delivered <- struct{}{}:
				default:
				}
				return nil
			})()
			for n := 1; time.Since(start) < time.Second; n++ {
				value := map[string]any{"n": n}
				source.Advance(context.Background(), value, []delta.Op{delta.Replace{Value: value}})
				for seen.Load() != int64(n) {
					select {
					case <-delivered:
					case <-time.After(5 * time.Second):
						t.Errorf("revision %d was never delivered", n)
						return
					}
				}
			}
		})
	}
	wg.Wait()
}
