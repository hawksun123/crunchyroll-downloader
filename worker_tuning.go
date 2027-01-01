package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limit automatic probing to twice the known-safe default to avoid excessive
// request bursts; numeric --workers values remain user-controlled.
const (
	autoWorkerMax      = defaultWorkers * 2
	workerCacheVersion = 3
)

var (
	workerCount            = defaultWorkers
	autoTuneWorkers        bool
	workersAutoTuned       bool
	workersAutoCached      bool
	workersAutoFallback    bool
	workersAutoSawOnDemand bool
	workerCacheWarning     string
	workersCachePath       string
	workersNetworkKey      string
	workerTuningMu         sync.Mutex
)

type workerCountRecord struct {
	Version int    `json:"version"`
	Network string `json:"network"`
	Workers int    `json:"workers"`
}

func configureWorkers(value string) error {
	if strings.EqualFold(strings.TrimSpace(value), "auto") {
		autoTuneWorkers = true
		workersAutoTuned = false
		workersAutoCached = false
		workersAutoFallback = false
		workersAutoSawOnDemand = false
		workerCacheWarning = ""
		cacheDir, err := os.UserCacheDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Could not locate the user cache directory; worker tuning will not be cached: %v\n", err)
		} else {
			workersCachePath = filepath.Join(cacheDir, "crunchyroll-downloader", "workers.json")
		}

		workersNetworkKey, err = networkFingerprint()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Could not identify the current network; worker tuning will not be cached: %v\n", err)
			return nil
		}
		if workersCachePath == "" {
			return nil
		}

		record, found, err := readWorkerCountCache(workersCachePath, workersNetworkKey)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Could not read the worker cache; will benchmark this network: %v\n", err)
			return nil
		}
		if found && record.Workers >= defaultWorkers && record.Workers <= autoWorkerMax {
			workerCount = record.Workers
			workersAutoTuned = true
			workersAutoCached = true
		}
		return nil
	}

	count, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("expected a positive number or \"auto\", got %q", value)
	}
	workerCount = max(count, 1)
	autoTuneWorkers = false
	workersAutoTuned = false
	workersAutoCached = false
	workersAutoFallback = false
	workersAutoSawOnDemand = false
	workerCacheWarning = ""
	return nil
}

func networkFingerprint() (string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", fmt.Errorf("listing network interfaces: %w", err)
	}

	var parts []string
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			return "", fmt.Errorf("reading addresses for %s: %w", iface.Name, err)
		}
		if len(addresses) == 0 {
			continue
		}
		addressStrings := make([]string, 0, len(addresses))
		for _, address := range addresses {
			addressStrings = append(addressStrings, address.String())
		}
		sort.Strings(addressStrings)
		parts = append(parts, strings.Join([]string{
			iface.Name,
			iface.HardwareAddr.String(),
			strings.Join(addressStrings, ","),
		}, "|"))
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("no active non-loopback network interface found")
	}
	sort.Strings(parts)

	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:]), nil
}

func readWorkerCountCache(path, network string) (workerCountRecord, bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return workerCountRecord{}, false, nil
	}
	if err != nil {
		return workerCountRecord{}, false, err
	}
	var record workerCountRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return workerCountRecord{}, false, err
	}
	if record.Version != workerCacheVersion || record.Network != network || record.Workers < defaultWorkers || record.Workers > autoWorkerMax {
		return workerCountRecord{}, false, nil
	}
	return record, true, nil
}

func writeWorkerCountCache(path, network string, workers int) error {
	if path == "" || network == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("creating cache directory: %w", err)
	}
	data, err := json.Marshal(workerCountRecord{Version: workerCacheVersion, Network: network, Workers: workers})
	if err != nil {
		return fmt.Errorf("encoding worker cache: %w", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("writing worker cache: %w", err)
	}
	return nil
}

func workerProgressStatus(onDemand bool) string {
	workerTuningMu.Lock()
	defer workerTuningMu.Unlock()
	if onDemand && autoTuneWorkers {
		workersAutoSawOnDemand = true
	}
	return workerProgressStatusLocked(onDemand)
}

func currentWorkerCount() int {
	workerTuningMu.Lock()
	defer workerTuningMu.Unlock()
	return max(workerCount, 1)
}

func workerProgressStatusLocked(onDemand bool) string {
	if !autoTuneWorkers {
		return ""
	}
	if !workersAutoTuned {
		if onDemand {
			return fmt.Sprintf("Workers: not applicable (on-demand track uses one request; default is %d)", defaultWorkers)
		}
		return fmt.Sprintf("Workers: tuning from the known-safe default of %d", defaultWorkers)
	}

	source := "auto-tuned"
	if workersAutoCached {
		source = "cached"
	}
	status := fmt.Sprintf("Workers: %d (%s)", workerCount, source)
	if workersAutoFallback {
		status += "; higher-concurrency probe failed, using best successful count"
	}
	if workerCacheWarning != "" {
		status += "; cache write failed"
	}
	if onDemand {
		status += "; this on-demand track uses one request"
	}
	return status
}

func workerStatusSummary() string {
	workerTuningMu.Lock()
	defer workerTuningMu.Unlock()
	if !autoTuneWorkers {
		return ""
	}
	if !workersAutoTuned {
		if workersAutoSawOnDemand {
			return fmt.Sprintf("Worker tuning not applicable: on-demand tracks use a single request (default setting: %d).", defaultWorkers)
		}
		return fmt.Sprintf("Worker auto-tuning did not complete; default is %d.", defaultWorkers)
	}
	source := "auto-tuned"
	if workersAutoCached {
		source = "cached"
	}
	summary := fmt.Sprintf("Worker count: %d (%s).", workerCount, source)
	if workersAutoFallback {
		summary += " A higher-concurrency probe failed, so the best successful count was kept."
	}
	if workerCacheWarning != "" {
		summary += " Cache write failed: " + workerCacheWarning
	}
	return summary
}

func tuneWorkersIfNeeded(w io.Writer, urls []string, fetch func(string) ([]byte, error), onProgress func(fetched int64)) (int, error) {
	workerTuningMu.Lock()
	defer workerTuningMu.Unlock()
	if !autoTuneWorkers || workersAutoTuned || len(urls) == 0 {
		return 0, nil
	}

	var (
		sampled  int
		fallback bool
		err      error
	)
	workerCount, sampled, fallback, err = benchmarkWorkers(w, urls, fetch, onProgress)
	if err != nil {
		return 0, err
	}
	workersAutoTuned = true
	workersAutoCached = false
	workersAutoFallback = fallback
	if err := writeWorkerCountCache(workersCachePath, workersNetworkKey, workerCount); err != nil {
		workerCacheWarning = err.Error()
	}
	setProgressStatus(workerProgressStatusLocked(false))
	return sampled, nil
}

func fetchWorkerBatch(urls []string, start, workers int, fetch func(string) ([]byte, error)) ([][]byte, time.Duration, error) {
	count := min(workers, len(urls)-start)
	batch := make([][]byte, count)
	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	started := time.Now()
	for i := range batch {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			data, err := fetch(urls[start+i])
			if err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
				return
			}
			batch[i] = data
		}(i)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, 0, firstErr
	}
	return batch, time.Since(started), nil
}

// benchmarkWorkers tests increasing concurrency levels against actual
// segments, writing each completed batch in order before testing the next one.
func benchmarkWorkers(w io.Writer, urls []string, fetch func(string) ([]byte, error), onProgress func(fetched int64)) (int, int, bool, error) {
	var (
		sampled   int
		bestRate  float64
		bestCount = defaultWorkers
		measured  bool
		fellBack  bool
	)
	levels := []int{defaultWorkers, defaultWorkers + 2, defaultWorkers + 6, autoWorkerMax}
	for _, level := range levels {
		remaining := len(urls) - sampled
		if remaining <= 0 {
			break
		}
		testWorkers := level
		if remaining < level {
			testWorkers = bestCount
		}

		batch, elapsed, err := fetchWorkerBatch(urls, sampled, testWorkers, fetch)
		stopTuning := false
		if err != nil {
			if !measured || testWorkers <= bestCount {
				return 0, 0, false, err
			}
			fellBack = true
			batch, elapsed, err = fetchWorkerBatch(urls, sampled, bestCount, fetch)
			if err != nil {
				return 0, 0, true, fmt.Errorf("retrying benchmark batch with %d workers: %w", bestCount, err)
			}
			stopTuning = true
		}

		var byteCount int64
		for _, data := range batch {
			byteCount += int64(len(data))
		}
		rate := float64(byteCount) / float64(elapsed)
		if level == defaultWorkers {
			bestRate = rate
			measured = true
		} else if !stopTuning && remaining >= level && rate > bestRate*1.10 {
			bestRate = rate
			bestCount = level
		}

		for _, data := range batch {
			if _, err := w.Write(data); err != nil {
				return 0, 0, fellBack, fmt.Errorf("writing benchmark segment %d: %w", sampled, err)
			}
			sampled++
			if onProgress != nil {
				onProgress(int64(sampled))
			}
		}
		if stopTuning || remaining < level {
			break
		}
	}
	return bestCount, sampled, fellBack, nil
}
