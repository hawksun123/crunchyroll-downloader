package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBenchmarkWorkersCanSelectAboveDefault(t *testing.T) {
	urls := segmentURLs(58)
	var output bytes.Buffer
	workers, sampled, fallback, err := benchmarkWorkers(&output, urls, func(url string) ([]byte, error) {
		i := indexOf(t, url)
		time.Sleep(20 * time.Millisecond)
		return bytes.Repeat([]byte{byte(i)}, 1024), nil
	}, nil)
	if err != nil {
		t.Fatalf("benchmarkWorkers returned %v, want nil", err)
	}
	if fallback {
		t.Fatal("benchmarkWorkers fell back despite successful probes")
	}
	if sampled != len(urls) {
		t.Fatalf("benchmarkWorkers sampled %d segments, want %d", sampled, len(urls))
	}
	if workers <= 10 || workers > autoWorkerMax {
		t.Fatalf("benchmarkWorkers selected %d workers, want 11-%d", workers, autoWorkerMax)
	}
	var want []byte
	for i := range urls {
		want = append(want, bytes.Repeat([]byte{byte(i)}, 1024)...)
	}
	if !bytes.Equal(output.Bytes(), want) {
		t.Fatalf("benchmark output is out of order or incomplete: got %d bytes, want %d", output.Len(), len(want))
	}
}

func TestWorkerCountCacheUsesNetworkFingerprint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "workers.json")
	if err := writeWorkerCountCache(path, "network-a", 14); err != nil {
		t.Fatalf("writeWorkerCountCache returned %v, want nil", err)
	}

	record, found, err := readWorkerCountCache(path, "network-a")
	if err != nil || !found || record.Workers != 14 {
		t.Fatalf("readWorkerCountCache = (%+v, %v, %v), want cached count 14", record, found, err)
	}
	if _, found, err := readWorkerCountCache(path, "network-b"); err != nil || found {
		t.Fatalf("different network cache = (found %v, error %v), want not found", found, err)
	}
}

func TestBenchmarkWorkersFallsBackToKnownSafeCount(t *testing.T) {
	urls := segmentURLs(40)
	var active atomic.Int32
	var output bytes.Buffer
	workers, sampled, fallback, err := benchmarkWorkers(&output, urls, func(url string) ([]byte, error) {
		if active.Add(1) > defaultWorkers {
			active.Add(-1)
			return nil, errors.New("simulated rate limit")
		}
		defer active.Add(-1)
		time.Sleep(5 * time.Millisecond)
		return []byte(url), nil
	}, nil)
	if err != nil {
		t.Fatalf("benchmarkWorkers returned %v, want fallback to succeed", err)
	}
	if workers != defaultWorkers {
		t.Fatalf("benchmarkWorkers selected %d workers, want known-safe default %d", workers, defaultWorkers)
	}
	if !fallback {
		t.Fatal("benchmarkWorkers did not report the failed higher-concurrency probe")
	}
	if sampled <= defaultWorkers || output.Len() == 0 {
		t.Fatalf("benchmarkWorkers sampled %d segments and wrote %d bytes, want successful baseline and fallback batches", sampled, output.Len())
	}
}

func TestConcurrentWorkerTuningRunsOnce(t *testing.T) {
	workerTuningMu.Lock()
	oldCount := workerCount
	oldAutoTune := autoTuneWorkers
	oldTuned := workersAutoTuned
	oldCached := workersAutoCached
	oldFallback := workersAutoFallback
	oldSawOnDemand := workersAutoSawOnDemand
	oldWarning := workerCacheWarning
	oldCachePath := workersCachePath
	oldNetworkKey := workersNetworkKey
	workerCount = defaultWorkers
	autoTuneWorkers = true
	workersAutoTuned = false
	workersAutoCached = false
	workersAutoFallback = false
	workersAutoSawOnDemand = false
	workerCacheWarning = ""
	workersCachePath = ""
	workersNetworkKey = ""
	workerTuningMu.Unlock()
	t.Cleanup(func() {
		clearProgressStatus()
		workerTuningMu.Lock()
		workerCount = oldCount
		autoTuneWorkers = oldAutoTune
		workersAutoTuned = oldTuned
		workersAutoCached = oldCached
		workersAutoFallback = oldFallback
		workersAutoSawOnDemand = oldSawOnDemand
		workerCacheWarning = oldWarning
		workersCachePath = oldCachePath
		workersNetworkKey = oldNetworkKey
		workerTuningMu.Unlock()
	})

	urls := segmentURLs(58)
	var fetchCalls atomic.Int32
	fetch := func(url string) ([]byte, error) {
		fetchCalls.Add(1)
		time.Sleep(time.Millisecond)
		return []byte(url), nil
	}

	type tuningResult struct {
		sampled int
		err     error
	}
	results := make([]tuningResult, 2)
	var outputs [2]bytes.Buffer
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i].sampled, results[i].err = tuneWorkersIfNeeded(&outputs[i], urls, fetch, nil)
		}(i)
	}
	wg.Wait()

	if got := fetchCalls.Load(); got != int32(len(urls)) {
		t.Fatalf("tuning fetched %d segments, want exactly %d across both tracks", got, len(urls))
	}
	if results[0].err != nil || results[1].err != nil {
		t.Fatalf("tuning errors = (%v, %v), want nil", results[0].err, results[1].err)
	}
	if got := results[0].sampled + results[1].sampled; got != len(urls) {
		t.Fatalf("both tracks report %d sampled segments, want %d total", got, len(urls))
	}
}

func TestWorkerCountCacheIgnoresInvalidCounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workers.json")
	if err := os.WriteFile(path, []byte(`{"version":3,"network":"network-a","workers":99}`), 0600); err != nil {
		t.Fatal(err)
	}

	if _, found, err := readWorkerCountCache(path, "network-a"); err != nil || found {
		t.Fatalf("invalid cache = (found %v, error %v), want not found", found, err)
	}
}

func TestWorkerCountCacheInvalidatesOlderVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workers.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"network":"network-a","workers":8}`), 0600); err != nil {
		t.Fatal(err)
	}

	if _, found, err := readWorkerCountCache(path, "network-a"); err != nil || found {
		t.Fatalf("old cache = (found %v, error %v), want not found", found, err)
	}
}
