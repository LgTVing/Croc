package adapt

import (
	"sync"
)

// CodecPrior holds default baseline measurements (bytes/sec and compression ratio)
// populated from Phase 1 micro-benchmarks on this machine so EMA never divides by 0.
type CodecPrior struct {
	EncBps float64 // single-thread encode throughput (raw bytes / sec)
	DecBps float64 // single-thread decode throughput (raw bytes / sec)
	Ratio  float64 // compressed / raw ratio
}

// MachineCryptoPrior captures AES-256-GCM throughput (bytes/sec) of croc's
// crypt.EncryptAEADTo and crypt.DecryptAEADInPlace measured in Phase 1.
var (
	DefaultCryptEncBps = 5500.0 * 1024 * 1024 // measured 5935 MB/s on host (AES-NI)
	DefaultCryptDecBps = 5200.0 * 1024 * 1024 // measured 5587 MB/s on host (AES-NI)
)

// DefaultPriors provides safe non-zero starting values for every codec (0x00..0x06),
// calibrated from Phase 1 micro-benchmarks on this host (TestMeasureHostPriors).
var DefaultPriors = [NumCodecs]CodecPrior{
	CodecRaw:         {EncBps: 1e12, DecBps: 1e12, Ratio: 1.00},
	CodecS2:          {EncBps: 900e6, DecBps: 3000e6, Ratio: 0.40},
	CodecZstdFast:    {EncBps: 360e6, DecBps: 2000e6, Ratio: 0.29},
	CodecZstdDefault: {EncBps: 300e6, DecBps: 1500e6, Ratio: 0.27},
	CodecZstdBetter:  {EncBps: 200e6, DecBps: 1500e6, Ratio: 0.26},
	CodecZstdBest:    {EncBps: 42e6, DecBps: 1000e6, Ratio: 0.25},
	CodecHuffman:     {EncBps: 750e6, DecBps: 200e6, Ratio: 0.65},
}

// BucketStats stores per-bucket EMA statistics for each codec.
// Buckets evolve cleanly across phases:
// - Phase 1 (T1=off, XFORM=off): single bucket 0
// - Phase 3 (T1=on): 2D buckets (H x L) -> up to 12 buckets
// - Phase 4 (XFORM=on): bucket index incorporates TransformID
type BucketStats struct {
	mu       sync.RWMutex
	Ratio    [NumCodecs]float64
	EncBps   [NumCodecs]float64
	DecBps   [NumCodecs]float64
	Samples  [NumCodecs]uint32
	LastBest CodecID
	HasBest  bool
}

// BucketSnapshot is a lock-free copy read by the cost model.
type BucketSnapshot struct {
	Ratio    [NumCodecs]float64
	EncBps   [NumCodecs]float64
	DecBps   [NumCodecs]float64
	Samples  [NumCodecs]uint32
	LastBest CodecID
	HasBest  bool
}

const (
	MaxBuckets = 64 // supports 12 (H x L) buckets * 5 TransformIDs
	emaGamma   = 0.25
)

// StatsTable manages EMA statistics across all buckets.
type StatsTable struct {
	buckets [MaxBuckets]BucketStats
}

func NewStatsTable() *StatsTable {
	st := &StatsTable{}
	for b := range st.buckets {
		for c := 0; c < NumCodecs; c++ {
			st.buckets[b].Ratio[c] = DefaultPriors[c].Ratio
			st.buckets[b].EncBps[c] = DefaultPriors[c].EncBps
			st.buckets[b].DecBps[c] = DefaultPriors[c].DecBps
		}
	}
	return st
}

// Snapshot copies a bucket's EMA values under a short read lock.
func (st *StatsTable) Snapshot(bucket int) BucketSnapshot {
	if bucket < 0 || bucket >= MaxBuckets {
		bucket = 0
	}
	bs := &st.buckets[bucket]
	bs.mu.RLock()
	snap := BucketSnapshot{
		Ratio:    bs.Ratio,
		EncBps:   bs.EncBps,
		DecBps:   bs.DecBps,
		Samples:  bs.Samples,
		LastBest: bs.LastBest,
		HasBest:  bs.HasBest,
	}
	bs.mu.RUnlock()
	return snap
}

// Update records an observed compression ratio and encode speed (bytes/sec) for
// codec c in bucket b. Outliers (e.g., GC pause giving absurdly low speed) are
// clamped gently so a single OS preempt does not poison the EMA.
func (st *StatsTable) Update(bucket int, c CodecID, ratio, encBps float64) {
	if bucket < 0 || bucket >= MaxBuckets {
		bucket = 0
	}
	idx := int(c & CodecMask)
	if idx >= NumCodecs {
		return
	}
	if ratio < 0.005 {
		ratio = 0.005
	}
	if ratio > 1.05 {
		ratio = 1.05
	}
	bs := &st.buckets[bucket]
	bs.mu.Lock()
	n := bs.Samples[idx]
	if n == 0 {
		bs.Ratio[idx] = ratio
		if encBps > 0 {
			bs.EncBps[idx] = encBps
		}
	} else {
		// Faster adaptation on first few samples, then steady EMA
		alpha := emaGamma
		if n < 4 {
			alpha = 0.5
		}
		bs.Ratio[idx] = (1-alpha)*bs.Ratio[idx] + alpha*ratio
		if encBps > 0 {
			// Guard against extreme GC pause / preempt outlier (< 10% of current EMA)
			if encBps < bs.EncBps[idx]*0.10 {
				encBps = bs.EncBps[idx] * 0.5
			}
			bs.EncBps[idx] = (1-alpha)*bs.EncBps[idx] + alpha*encBps
		}
	}
	bs.Samples[idx] = n + 1
	bs.mu.Unlock()
}

// SetLastBest records the currently active codec for hysteresis tracking.
func (st *StatsTable) SetLastBest(bucket int, c CodecID) {
	if bucket < 0 || bucket >= MaxBuckets {
		bucket = 0
	}
	bs := &st.buckets[bucket]
	bs.mu.Lock()
	bs.LastBest = c
	bs.HasBest = true
	bs.mu.Unlock()
}
