package adapt

import "math"

// CostModel implements the bottleneck-rate cost model from agent.md §2.3:
//
//   rate_send(c) = W_enc / (1/v_enc(c) + r(c)/v_crypt_enc)
//   rate_wire(c) = B_eff / r(c)
//   rate_recv(c) = W_dec / (r(c)/v_crypt_dec + 1/v_dec(c))
//   rate(c)      = min(rate_send(c), rate_wire(c), rate_recv(c))
//   c*           = argmax rate(c)
//
// Includes tie-break (<3% => prefer lower CPU codec) and hysteresis (switch
// only if >=5% better than current bucket winner).
type CostModel struct {
	WEnc        float64
	WDec        float64
	CryptEncBps float64
	CryptDecBps float64
	TieBreakPct float64 // default 0.03
	Hysteresis  float64 // default 0.05
}

func NewCostModel(wEnc, wDec int) *CostModel {
	if wEnc < 1 {
		wEnc = 1
	}
	if wDec < 1 {
		wDec = 1
	}
	return &CostModel{
		WEnc:        float64(wEnc),
		WDec:        float64(wDec),
		CryptEncBps: DefaultCryptEncBps,
		CryptDecBps: DefaultCryptDecBps,
		TieBreakPct: 0.03,
		Hysteresis:  0.05,
	}
}

// CodecCostRank returns CPU heaviness ordering (lower = lighter CPU).
func codecCPURank(c CodecID) int {
	switch c & CodecMask {
	case CodecRaw:
		return 0
	case CodecS2:
		return 1
	case CodecZstdFast:
		return 2
	case CodecZstdDefault:
		return 3
	case CodecZstdBetter:
		return 4
	case CodecZstdBest:
		return 5
	default:
		return 6
	}
}

// EffectiveRate computes expected end-to-end throughput (in raw input bytes/sec)
// for codec c given bucket statistics and effective network bandwidth bEff (bytes/sec).
func (cm *CostModel) EffectiveRate(c CodecID, snap BucketSnapshot, bEff float64) float64 {
	if bEff <= 0 {
		bEff = 125_000 // 1 Mbps floor
	}
	idx := int(c & CodecMask)
	r := snap.Ratio[idx]
	if r <= 0 {
		r = 1.0
	}
	// Include framing overhead (1B codec header + ~12B zstd frame header / 32KiB)
	effR := r
	if c == CodecRaw {
		effR = 1.0 + 1.0/float64(DefaultChunkSize)
	} else if c >= CodecZstdFast && c <= CodecZstdBest {
		effR = r + 13.0/float64(DefaultChunkSize)
	} else {
		effR = r + 5.0/float64(DefaultChunkSize)
	}

	rateWire := bEff / effR

	var rateSend, rateRecv float64
	if c == CodecRaw {
		rateSend = cm.WEnc * cm.CryptEncBps
		rateRecv = cm.WDec * cm.CryptDecBps
	} else {
		vEnc := snap.EncBps[idx]
		vDec := snap.DecBps[idx]
		if vEnc <= 0 {
			vEnc = DefaultPriors[idx].EncBps
		}
		if vDec <= 0 {
			vDec = DefaultPriors[idx].DecBps
		}
		rateSend = cm.WEnc / (1.0/vEnc + effR/cm.CryptEncBps)
		rateRecv = cm.WDec / (effR/cm.CryptDecBps + 1.0/vDec)
	}

	return math.Min(rateSend, math.Min(rateWire, rateRecv))
}

// EligibleCodecs returns the v2 candidate codecs appropriate for bEff (bytes/sec).
// Per agent.md §2.2: CodecZstdBest is only enabled on slow links (< ~10 Mbps = 1.25 MB/s).
func EligibleCodecs(bEff float64) []CodecID {
	const slowLinkBytesPerSec = 10.0 * 1_000_000.0 / 8.0 // 10 Mbps
	if bEff < slowLinkBytesPerSec {
		return []CodecID{CodecRaw, CodecS2, CodecZstdFast, CodecZstdDefault, CodecZstdBetter, CodecZstdBest}
	}
	return []CodecID{CodecRaw, CodecS2, CodecZstdFast, CodecZstdDefault, CodecZstdBetter}
}

// Select chooses the best codec according to bottleneck rate, tie-break, and hysteresis.
func (cm *CostModel) Select(snap BucketSnapshot, bEff float64, coldStart bool) (CodecID, float64) {
	candidates := EligibleCodecs(bEff)

	bestCodec := CodecRaw
	bestRate := -1.0

	for _, c := range candidates {
		// Cold-start safety bias (§2.4 step 4): before any real link measurement,
		// if data looks compressible (prior/observed s2 ratio < 0.85), avoid
		// prematurely picking raw due to optimistic bandwidth prior.
		rate := cm.EffectiveRate(c, snap, bEff)
		if coldStart && c == CodecRaw && snap.Ratio[CodecS2] < 0.85 && bEff < 25e6 {
			rate *= 0.85
		}
		if bestRate < 0 {
			bestCodec = c
			bestRate = rate
			continue
		}
		// Tie-break (§2.3): within 3%, prefer lighter CPU codec
		diff := (rate - bestRate) / math.Max(bestRate, 1.0)
		if diff > cm.TieBreakPct {
			bestCodec = c
			bestRate = rate
		} else if math.Abs(diff) <= cm.TieBreakPct && codecCPURank(c) < codecCPURank(bestCodec) {
			bestCodec = c
			bestRate = rate
		}
	}

	// Hysteresis (§2.3): keep previous bucket winner unless new choice improves >= 5%
	if snap.HasBest {
		prev := snap.LastBest
		// Only apply hysteresis if prev is still eligible
		prevEligible := false
		for _, c := range candidates {
			if c == prev {
				prevEligible = true
				break
			}
		}
		if prevEligible && prev != bestCodec {
			prevRate := cm.EffectiveRate(prev, snap, bEff)
			if bestRate < prevRate*(1.0+cm.Hysteresis) {
				return prev, prevRate
			}
		}
	}

	return bestCodec, bestRate
}

// SelectRuleBased implements the T3=off fallback (simple bandwidth-threshold rule).
func SelectRuleBased(bEff float64, incompressible bool) CodecID {
	if incompressible {
		return CodecRaw
	}
	mbps := bEff * 8.0 / 1_000_000.0
	switch {
	case mbps < 5:
		return CodecZstdBest
	case mbps < 20:
		return CodecZstdBetter
	case mbps < 80:
		return CodecZstdDefault
	case mbps < 250:
		return CodecZstdFast
	default:
		return CodecS2
	}
}
