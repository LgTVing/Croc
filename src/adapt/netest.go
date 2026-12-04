package adapt

import (
	"sync"
	"sync/atomic"
	"time"
)

// NetSnapshot is an immutable lock-free snapshot read on the hot path by
// every sender worker goroutine.
type NetSnapshot struct {
	EffBandwidthBps float64 // smoothed effective bandwidth (wire bytes / sec)
	LastObsBps      float64 // most recent window observation
	WriteBlockRatio float64 // mean write-block ratio across active connections [0, 1]
	LinkLimited     bool    // true iff write_block_ratio >= threshold in last window
	HasRealSample   bool    // true once at least one valid window sample has arrived
	ActiveConns     int     // number of data connections reporting writes
}

// NetEstimator implements agent.md §2.4 (T2):
//   - Aggregates wire bytes and Write() blocking duration across all parallel
//     data connections of croc.
//   - Uses window >= max(100ms, 256 KiB) (or >= 100ms on slow links once >= 32 KiB written)
//     so single-chunk TCP send buffer absorption does not fool the estimator.
//   - Computes write_block_ratio = mean_over_conns(sum(write_dur_conn) / wall_elapsed)
//     in [0, 1] to set link_limited and prevent the slow-compression feedback loop.
//   - Asymmetric EWMA: reacts faster to bandwidth drops (alphaDown=0.35), smoothly
//     to increases (alphaUp=0.20).
type NetEstimator struct {
	mu            sync.Mutex
	windowStart   time.Time
	windowBytes   int64
	connWriteNsec map[int]int64 // workerID -> accumulated write duration in window
	bEff          float64
	hasSample     bool
	alphaDown     float64
	alphaUp       float64
	blockThresh   float64
	minWindowDur  time.Duration
	minWindowByte int64

	snap atomic.Pointer[NetSnapshot]
}

// NewNetEstimator initializes T2 with a conservative prior based on connection
// type and handshake RTT (agent.md §2.4 step 4).
func NewNetEstimator(isLocal bool, handshakeRTT time.Duration, initialConns int) *NetEstimator {
	if initialConns < 1 {
		initialConns = 1
	}
	priorMbps := 10.0 // conservative default for unknown/high-RTT relay
	if isLocal {
		priorMbps = 100.0
	} else if handshakeRTT > 0 && handshakeRTT < 25*time.Millisecond {
		priorMbps = 20.0
	}
	priorBps := priorMbps * 1_000_000.0 / 8.0

	ne := &NetEstimator{
		windowStart:   time.Now(),
		connWriteNsec: make(map[int]int64, 8),
		bEff:          priorBps,
		alphaDown:     0.35,
		alphaUp:       0.20,
		blockThresh:   0.45,
		minWindowDur:  100 * time.Millisecond,
		minWindowByte: 32 * 1024, // at 1 Mbps, 100ms is ~12.5 KiB -> 32 KiB takes ~256ms
	}
	ne.snap.Store(&NetSnapshot{
		EffBandwidthBps: priorBps,
		LastObsBps:      priorBps,
		WriteBlockRatio: 0,
		LinkLimited:     false,
		HasRealSample:   false,
		ActiveConns:     initialConns,
	})
	return ne
}

// NewFixedNetEstimator creates a constant-bandwidth snapshot for T2=off (ablation #3).
func NewFixedNetEstimator(mbps float64, conns int) *NetEstimator {
	if mbps <= 0 {
		mbps = 50.0
	}
	if conns < 1 {
		conns = 1
	}
	bps := mbps * 1_000_000.0 / 8.0
	ne := &NetEstimator{
		windowStart:   time.Now(),
		connWriteNsec: make(map[int]int64),
		bEff:          bps,
		hasSample:     true,
	}
	ne.snap.Store(&NetSnapshot{
		EffBandwidthBps: bps,
		LastObsBps:      bps,
		WriteBlockRatio: 1.0,
		LinkLimited:     true,
		HasRealSample:   true,
		ActiveConns:     conns,
	})
	return ne
}

// Snapshot returns the current lock-free network estimate.
func (ne *NetEstimator) Snapshot() NetSnapshot {
	if p := ne.snap.Load(); p != nil {
		return *p
	}
	return NetSnapshot{EffBandwidthBps: 1.25e6, ActiveConns: 1}
}

// RecordWrite is called by each sender connection goroutine after dataConn.Send().
// wireBytes is the exact framed bytes written to the socket; writeDur is the
// wall time spent blocked inside dataConn.Send().
func (ne *NetEstimator) RecordWrite(workerID int, wireBytes int, writeDur time.Duration) {
	ne.RecordWriteAt(workerID, wireBytes, writeDur, time.Now())
}

// RecordWriteAt is the deterministic-clock variant used by unit tests.
func (ne *NetEstimator) RecordWriteAt(workerID int, wireBytes int, writeDur time.Duration, now time.Time) {
	if wireBytes <= 0 {
		return
	}
	ne.mu.Lock()
	ne.windowBytes += int64(wireBytes)
	ne.connWriteNsec[workerID] += writeDur.Nanoseconds()

	elapsed := now.Sub(ne.windowStart)
	// Window close policy:
	//  - Normal: elapsed >= 100ms AND windowBytes >= minBytes
	//  - Fast-link early close: windowBytes >= 256 KiB AND elapsed >= 20ms
	//  - Sudden drop cap: elapsed >= 200ms AND windowBytes >= 16 KiB (ensures <0.5s
	//    convergence when bandwidth plunges e.g. 50 -> 1 Mbps!)
	minBytes := ne.minWindowByte
	if ne.bEff > 5_000_000 { // > 40 Mbps
		minBytes = 256 * 1024
	}
	readyNormal := elapsed >= ne.minWindowDur && ne.windowBytes >= minBytes
	readyFastLink := elapsed >= 20*time.Millisecond && ne.windowBytes >= 256*1024
	readySlowDrop := elapsed >= 200*time.Millisecond && ne.windowBytes >= 16*1024
	if !readyNormal && !readyFastLink && !readySlowDrop {
		ne.mu.Unlock()
		return
	}

	elapsedSec := elapsed.Seconds()
	bObs := float64(ne.windowBytes) / elapsedSec

	// Compute mean write_block_ratio across active connections, clamped to [0, 1].
	active := len(ne.connWriteNsec)
	if active < 1 {
		active = 1
	}
	var ratioSum float64
	wallNsec := float64(elapsed.Nanoseconds())
	for _, ns := range ne.connWriteNsec {
		r := float64(ns) / wallNsec
		if r > 1.0 {
			r = 1.0
		}
		if r < 0 {
			r = 0
		}
		ratioSum += r
	}
	blockRatio := ratioSum / float64(active)
	linkLimited := blockRatio >= ne.blockThresh

	// Update B_eff per agent.md §2.4 step 2:
	// - If link_limited: update normally with asymmetric EWMA (faster downward response).
	// - If NOT link_limited (CPU-bound): B_obs is only a LOWER BOUND -> only raise B_eff,
	//   NEVER pull B_eff downward (prevents slow-compression feedback loop).
	if linkLimited {
		if !ne.hasSample {
			ne.bEff = bObs
		} else if bObs < ne.bEff {
			// Fast drop detection: if bandwidth plunged > 3x (e.g. 50 -> 1 Mbps),
			// converge within < 0.5s by boosting alpha.
			alpha := ne.alphaDown
			if bObs < ne.bEff*0.33 {
				alpha = 0.72
			}
			ne.bEff = (1-alpha)*ne.bEff + alpha*bObs
		} else {
			alpha := ne.alphaUp
			if bObs > ne.bEff*3.0 {
				alpha = 0.55
			}
			ne.bEff = (1-alpha)*ne.bEff + alpha*bObs
		}
		ne.hasSample = true
	} else {
		// CPU-bound: B_obs is a lower bound on link capacity
		if bObs > ne.bEff {
			if !ne.hasSample {
				ne.bEff = bObs
			} else {
				ne.bEff = (1-ne.alphaUp)*ne.bEff + ne.alphaUp*bObs
			}
			ne.hasSample = true
		}
	}

	// Reset window
	ne.windowStart = now
	ne.windowBytes = 0
	for k := range ne.connWriteNsec {
		delete(ne.connWriteNsec, k)
	}

	newSnap := &NetSnapshot{
		EffBandwidthBps: ne.bEff,
		LastObsBps:      bObs,
		WriteBlockRatio: blockRatio,
		LinkLimited:     linkLimited,
		HasRealSample:   ne.hasSample,
		ActiveConns:     active,
	}
	ne.mu.Unlock()
	ne.snap.Store(newSnap)
}
