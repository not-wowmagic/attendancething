package cli

import (
	"fmt"
	"io"
	stdhttp "net/http"
	"sort"
	"sync"
	"time"
)

// runLoadcheck implements `attendancething loadcheck [--url URL]
// [--requests N] [--workers N]` (scripts/load_check.py:18-27): N GETs
// across workers goroutines, 5s timeout each, HTTP 200 required,
// then the Python-shaped one-line summary.
func runLoadcheck(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("loadcheck")
	url := fs.String("url", "http://127.0.0.1:8000/health", "target URL")
	requests := fs.Int("requests", 1000, "total requests")
	workers := fs.Int("workers", 50, "concurrent workers")
	if code := parseFlags(fs, args, "loadcheck", stdout, stderr); code >= 0 {
		return code
	}
	if code := rejectArgs(fs, "loadcheck", stdout, stderr); code >= 0 {
		return code
	}
	if *requests < 1 || *workers < 1 {
		fmt.Fprintf(stderr, "loadcheck: --requests and --workers must be at least 1 (got requests=%d workers=%d)\n", *requests, *workers)
		fmt.Fprint(stderr, HelpText("loadcheck"))
		return exitUsage
	}
	client := &stdhttp.Client{Timeout: 5 * time.Second}
	durations, err := fetchTimes(client, *url, *requests, *workers)
	if err != nil {
		return failRuntime(stderr, err)
	}
	p50, p95, max := percentiles(durations)
	fmt.Fprintf(stdout, "requests=%d p50=%.1fms p95=%.1fms max=%.1fms\n",
		len(durations), p50*1000, p95*1000, max*1000)
	return exitOK
}

// fetchTimes runs requests GETs of url across workers goroutines and
// returns per-request durations in seconds. The first failure (any
// transport error or non-200 status) fails the whole run, like
// Python's pool.map raising.
func fetchTimes(client *stdhttp.Client, url string, requests, workers int) ([]float64, error) {
	jobs := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	durations := make([]float64, 0, requests)
	var firstErr error
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range jobs {
				d, err := fetchOnce(client, url)
				mu.Lock()
				if err != nil {
					if firstErr == nil {
						firstErr = err
					}
				} else {
					durations = append(durations, d)
				}
				mu.Unlock()
			}
		}()
	}
	for i := 0; i < requests; i++ {
		jobs <- struct{}{}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return durations, nil
}

func fetchOnce(client *stdhttp.Client, url string) (float64, error) {
	// Python parity (scripts/load_check.py:10-15): the timer stops
	// after the response headers/status, before any body read.
	start := time.Now()
	resp, err := client.Get(url)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		return 0, fmt.Errorf("GET %s: status %d", url, resp.StatusCode)
	}
	return time.Since(start).Seconds(), nil
}

// percentiles replicates scripts/load_check.py:26's indexes on the
// sorted durations: p50 = d[n/2], p95 = d[int(n*0.95)-1] (clamped at
// 0 for n=1, where Python's -1 wraps to the sole element), max = d[n-1].
// The input slice is not modified.
func percentiles(durations []float64) (p50, p95, max float64) {
	sorted := append([]float64(nil), durations...)
	sort.Float64s(sorted)
	n := len(sorted)
	p95Idx := int(float64(n)*0.95) - 1
	if p95Idx < 0 {
		p95Idx = 0
	}
	if p95Idx >= n {
		p95Idx = n - 1
	}
	return sorted[n/2], sorted[p95Idx], sorted[n-1]
}
