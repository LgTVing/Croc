package adapt

import (
	"encoding/binary"
	"math"
)

// ProbeFeatures holds lightweight per-chunk features computed by ChunkGate (T1).
// NOTE (agent.md §1b.2): ChunkGate is the team's own design, NOT GPX's FileProbe.
type ProbeFeatures struct {
	Entropy     float64 // Shannon entropy H in [0, 8] (bits/byte) on 2 KiB sample
	UniqueBytes int     // distinct byte values seen in sample [0, 256]
	MatchRatio  float64 // 4-byte rolling hash collision/match rate L in [0, 1]
	Bucket      int     // 2D bucket index (H_bin * 3 + L_bin) in [0, 11]
	BypassRaw   bool    // true => chunk looks incompressible, bypass compression
}

// ChunkGate thresholds (calibrated against real datasets in Phase 3, §2.5).
// Note: 2 KiB random sample has small-sample Miller-Madow bias (~7.90 bits instead of 8.0),
// so default bypass threshold is calibrated conservatively at H > 7.72 && L < 0.035 && U >= 248.
var (
	GateEntropyBypass = 7.72
	GateMatchBypass   = 0.035
	GateUniqueBypass  = 248
)

// ProbeChunkFast runs a zero-allocation, stack-only single-pass probe over 4 slices
// of 512 bytes evenly spaced across the chunk (2 KiB total).
// Target latency: < 5-10 microseconds per 32 KiB chunk (0 heap allocs).
func ProbeChunkFast(chunk []byte) ProbeFeatures {
	n := len(chunk)
	if n < 64 {
		return ProbeFeatures{BypassRaw: true}
	}

	var freq [256]uint16
	var hashTab [1024]uint32 // 4 KiB on stack -> 0 heap allocs
	var sampleCount int
	var matchChecks int
	var matchHits int

	const sliceLen = 512
	if n <= 4*sliceLen {
		sampleSlice(chunk, &freq, &hashTab, &sampleCount, &matchChecks, &matchHits)
	} else {
		// 4 evenly spaced 512-byte slices: 0, 1/3, 2/3, end-512
		starts := [4]int{
			0,
			(n - sliceLen) / 3,
			(2 * (n - sliceLen)) / 3,
			n - sliceLen,
		}
		for _, s := range starts {
			sampleSlice(chunk[s:s+sliceLen], &freq, &hashTab, &sampleCount, &matchChecks, &matchHits)
		}
	}

	unique := 0
	var ent float64
	invN := 1.0 / float64(sampleCount)
	for i := 0; i < 256; i++ {
		c := freq[i]
		if c > 0 {
			unique++
			p := float64(c) * invN
			ent -= p * math.Log2(p)
		}
	}

	matchRatio := 0.0
	if matchChecks > 0 {
		matchRatio = float64(matchHits) / float64(matchChecks)
	}

	// 2D bucket (H x L) per agent.md §2.5:
	// H bins: 0 (<4.0), 1 (4.0..5.8), 2 (5.8..7.2), 3 (>=7.2)
	// L bins: 0 (<0.08), 1 (0.08..0.30), 2 (>=0.30)
	hBin := 0
	switch {
	case ent < 4.0:
		hBin = 0
	case ent < 5.8:
		hBin = 1
	case ent < 7.2:
		hBin = 2
	default:
		hBin = 3
	}
	lBin := 0
	switch {
	case matchRatio < 0.08:
		lBin = 0
	case matchRatio < 0.30:
		lBin = 1
	default:
		lBin = 2
	}

	bypass := ent > GateEntropyBypass && matchRatio < GateMatchBypass && unique >= GateUniqueBypass

	return ProbeFeatures{
		Entropy:     ent,
		UniqueBytes: unique,
		MatchRatio:  matchRatio,
		Bucket:      hBin*3 + lBin,
		BypassRaw:   bypass,
	}
}

func sampleSlice(buf []byte, freq *[256]uint16, hashTab *[1024]uint32, sampleCount, matchChecks, matchHits *int) {
	n := len(buf)
	for i := 0; i < n; i++ {
		freq[buf[i]]++
	}
	*sampleCount += n

	// 4-byte fast LZ77-like match estimator (step 2 bytes for speed)
	for i := 0; i+4 <= n; i += 2 {
		v := binary.LittleEndian.Uint32(buf[i : i+4])
		h := (v * 0x1e35a7bd) >> 22 // 10-bit index [0..1023]
		if hashTab[h] == v && v != 0 {
			*matchHits++
		} else {
			hashTab[h] = v
		}
		*matchChecks++
	}
}
