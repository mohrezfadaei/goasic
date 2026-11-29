package contextutil

import (
	"context"
	"time"
)

// Err also detects a deadline that has elapsed before the context timer runs.
// A socket deadline can wake a caller during that interval.
func Err(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}
