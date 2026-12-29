package ai

import (
	"context"
	"sync"
	"time"
)

// partsAtOnce are read side by side once the first part answered.
const partsAtOnce = 3

// retryWaits is how long a part waits when the provider asks to slow down.
// Giving up at once would throw away the parts that were already read.
var retryWaits = []time.Duration{20 * time.Second, 40 * time.Second}

// inParts reads the parts of a file and returns their answers in order. The
// first part goes alone: it finds out whether the model accepts the request at
// all, and a provider can reuse its copy of the file. An error of any part ends
// the reading.
func inParts[P, A any](ctx context.Context, parts []P, read func(context.Context, P) (A, error)) ([]A, error) {
	answers := make([]A, len(parts))
	var err error
	if answers[0], err = read(ctx, parts[0]); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	slots := make(chan struct{}, partsAtOnce)
	for i := 1; i < len(parts); i++ {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			answer, err := read(ctx, parts[i])
			if err != nil {
				cancel(err)
				return
			}
			answers[i] = answer
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	return answers, nil
}
