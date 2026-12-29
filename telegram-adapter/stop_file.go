package main

import (
	"context"
	"os"
	"time"
)

func watchStopFile(ctx context.Context, cancel context.CancelFunc) {
	path := os.Getenv("SECRETARY_STOP_FILE")
	if path == "" {
		return
	}
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := os.Stat(path); err == nil {
					cancel()
					return
				}
			}
		}
	}()
}
