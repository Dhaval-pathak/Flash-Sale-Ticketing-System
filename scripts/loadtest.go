//go:build ignore

package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	baseURL := flag.String("url", "http://localhost:3000", "API base URL")
	concurrency := flag.Int("c", 100, "number of concurrent reservation goroutines")
	ticketType := flag.String("tier", "VIP", "ticket tier to contend for")
	flag.Parse()

	client := &http.Client{Timeout: 10 * time.Second}

	// Reset database first so capacity starts clean.
	reqReset, _ := http.NewRequest(http.MethodPost, *baseURL+"/api/admin/reset", nil)
	respReset, err := client.Do(reqReset)
	if err != nil {
		panic(fmt.Errorf("reset failed: %w", err))
	}
	_ = respReset.Body.Close()

	users := []string{"usr_alice", "usr_bob", "usr_charlie"}
	var okCount, conflictCount, rateLimitCount, errCount atomic.Int64
	latencies := make([]time.Duration, *concurrency)

	var wg sync.WaitGroup
	wg.Add(*concurrency)
	startAll := time.Now()

	for i := 0; i < *concurrency; i++ {
		go func(idx int) {
			defer wg.Done()
			payload, _ := json.Marshal(map[string]any{
				"userId":         users[idx%len(users)],
				"eventId":        "evt_demo_concert",
				"ticketType":     *ticketType,
				"quantity":       1,
				"idempotencyKey": fmt.Sprintf("load_%d_%d", startAll.UnixNano(), idx),
			})
			t0 := time.Now()
			resp, err := client.Post(*baseURL+"/api/reserve", "application/json", bytes.NewReader(payload))
			latencies[idx] = time.Since(t0)
			if err != nil {
				errCount.Add(1)
				return
			}
			_ = resp.Body.Close()

			switch resp.StatusCode {
			case http.StatusCreated:
				okCount.Add(1)
			case http.StatusConflict:
				conflictCount.Add(1)
			case http.StatusTooManyRequests:
				rateLimitCount.Add(1)
			default:
				errCount.Add(1)
			}
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(startAll)

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p95 := latencies[int(float64(len(latencies))*0.95)]
	p99 := latencies[int(float64(len(latencies))*0.99)]
	rps := float64(*concurrency) / elapsed.Seconds()

	fmt.Printf("Flash-Sale Concurrency Benchmark (%s tier, %d goroutines)\n", *ticketType, *concurrency)
	fmt.Printf("  Total Time : %v (%.1f req/s)\n", elapsed.Round(time.Millisecond), rps)
	fmt.Printf("  201 Created: %d\n", okCount.Load())
	fmt.Printf("  409 SoldOut: %d\n", conflictCount.Load())
	fmt.Printf("  429 Limited: %d\n", rateLimitCount.Load())
	fmt.Printf("  Errors     : %d\n", errCount.Load())
	fmt.Printf("  p95 / p99  : %v / %v\n", p95.Round(time.Millisecond), p99.Round(time.Millisecond))
}
