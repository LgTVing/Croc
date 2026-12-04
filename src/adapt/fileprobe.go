package adapt

import (
	"math"
)

// FileProbeResult summarizes structural periodicity detected on a file/region prefix.
type FileProbeResult struct {
	Spec     TransformSpec
	H0       float64
	R1       float64
	BestP    int
	BestDelH float64
}

// ProbeFileStructure implements Phase 4.2 (II-lite FileProbe, inspired by GPX
// arXiv:2610.02236v2). Runs once per file or per >= 4 MiB region on a prefix
// M = min(N, 16384) bytes. Budget: <= 500 us/call, pure Go, zero heap allocs.
//
// Adversarial controls guaranteed to return XformIdentity:
//   - N < 1024
//   - all-zeros (H0 < 0.05)
//   - random / incompressible (H0 > 7.90 and max delta-H below threshold)
//   - permuted text (no lag periodicity -> delta-H <= 0)
//   - ASCII text/CSV (high printable ASCII ratio or r1 >= 0.60)
func ProbeFileStructure(prefix []byte) FileProbeResult {
	n := len(prefix)
	if n < 1024 {
		return FileProbeResult{Spec: TransformSpec{ID: XformIdentity}}
	}
	m := n
	if m > 16384 {
		m = 16384
	}
	buf := prefix[:m]

	// 1. Base byte histogram H0, mean/variance for lag-1 correlation r1, and ASCII check.
	var hist [256]uint32
	var sum float64
	var asciiCount int
	for i := 0; i < m; i++ {
		b := buf[i]
		hist[b]++
		sum += float64(b)
		if (b >= 32 && b <= 126) || b == '\n' || b == '\r' || b == '\t' {
			asciiCount++
		}
	}

	invM := 1.0 / float64(m)
	h0 := entropyFromHist(&hist, m)

	// Degenerate constant/all-zero guard
	if h0 < 0.05 {
		return FileProbeResult{Spec: TransformSpec{ID: XformIdentity}, H0: h0}
	}

	// Plain text / CSV guard: structural binary transforms hurt or don't help ASCII prose/CSV
	if float64(asciiCount)*invM > 0.90 {
		return FileProbeResult{Spec: TransformSpec{ID: XformIdentity}, H0: h0}
	}

	// Compute lag-1 autocorrelation r1
	mean := sum * invM
	var varSum, cov1 float64
	for i := 0; i < m; i++ {
		d := float64(buf[i]) - mean
		varSum += d * d
		if i+1 < m {
			cov1 += d * (float64(buf[i+1]) - mean)
		}
	}
	r1 := 0.0
	if varSum > 1e-9 {
		r1 = cov1 / varSum
	}
	if r1 >= 0.60 {
		return FileProbeResult{Spec: TransformSpec{ID: XformIdentity}, H0: h0, R1: r1}
	}

	// 2. Check BF16 exponent-concentration signature before general lag-p:
	// In IEEE BF16 little-endian 2-byte weights, the 8-bit exponent spans bits [7..14]
	// across byte boundaries, so BF16_Ortho extracts E with dramatically lower entropy
	// than raw bytes AND lower than plain stride-2 byte-level delta!
	var bf16EHist [256]uint32
	var bf16SMHist [256]uint32
	pairs := m / 2
	for i := 0; i < pairs; i++ {
		lo := buf[2*i]
		hi := buf[2*i+1]
		e := ((hi & 0x7F) << 1) | (lo >> 7)
		sm := (hi & 0x80) | (lo & 0x7F)
		bf16EHist[e]++
		bf16SMHist[sm]++
	}
	hBF16E := entropyFromHist(&bf16EHist, pairs)
	hBF16SM := entropyFromHist(&bf16SMHist, pairs)
	// Also compare plain byte-1 (odd bytes) entropy to distinguish BF16 from 16-bit PCM WAV!
	// In 16-bit PCM, odd bytes (high byte) already have low entropy; in BF16, exponent is
	// split across lo[7] and hi[0..6], so E has MUCH lower entropy than both lo and hi,
	// while SM stays near-uniform (~7.5-8.0 bits) because sign + 7-bit mantissa are random!
	var evenHist, oddHist [256]uint32
	for i := 0; i < pairs; i++ {
		evenHist[buf[2*i]]++
		oddHist[buf[2*i+1]]++
	}
	hEven := entropyFromHist(&evenHist, pairs)
	hOdd := entropyFromHist(&oddHist, pairs)
	hBF16Avg := 0.5 * (hBF16E + hBF16SM)

	// BF16 signature: E (8-bit exponent without sign) is tightly concentrated (< 4.5 bits),
	// SM (sign + 7-bit mantissa) and even bytes stay near-uniform (> 7.2 bits), and
	// BF16_Ortho saves >= 0.40 bits/byte over base H0 while separating sign from exponent
	// (hOdd - hBF16E >= 0.15, or hBF16E < 3.5 with high-entropy mantissa).
	if hBF16E < 4.5 && hBF16SM > 7.2 && hEven > 7.2 && (h0-hBF16Avg) >= 0.40 && (hOdd-hBF16E >= 0.15 || hBF16E < 3.5) {
		return FileProbeResult{
			Spec:     TransformSpec{ID: XformBF16Ortho},
			H0:       h0,
			R1:       r1,
			BestP:    2,
			BestDelH: h0 - hBF16Avg,
		}
	}

	// 3. Scan lag-p delta entropy ΔH_p = H0(B) - H0(Δ_p B mod 256) for candidate periods.
	// Using a single stack histogram reused per p (zero heap allocs).
	// Candidate periods: 2..64 (covering stride-2, 4/8/16/28/32/64-byte structs).
	minThresh := math.Max(0.10, 255.0/(float64(m)*math.Ln2))
	// Use 4096-byte sub-prefix for fast lag scan (keeps FileProbe well under 300 us!)
	scanLen := m
	if scanLen > 4096 {
		scanLen = 4096
	}
	// Recompute H0 on exact same scanLen so ΔH_p cancels Miller-Madow small-sample bias!
	var baseHist [256]uint32
	for i := 0; i < scanLen; i++ {
		baseHist[buf[i]]++
	}
	h0Scan := entropyFromHist(&baseHist, scanLen)
	minThresh = math.Max(0.10, 255.0/(float64(scanLen)*math.Ln2))

	var delH [65]float64
	var diffHist [256]uint32
	bestP := 0
	bestVal := 0.0

	for p := 2; p <= 64; p++ {
		clear(diffHist[:])
		cnt := scanLen - p
		for i := p; i < scanLen; i++ {
			diffHist[buf[i]-buf[i-p]]++
		}
		hp := entropyFromHist(&diffHist, cnt)
		dh := h0Scan - hp
		delH[p] = dh
		if dh > bestVal {
			bestVal = dh
			bestP = p
		}
	}

	// Harmonic gating (factor 1.05 per agent.md Phase 4.2): prefer fundamental period p
	// over multiples (2p, 3p, ...) unless the multiple beats p by >= 5%.
	if bestP > 0 && bestVal >= minThresh {
		for cand := 2; cand < bestP; cand++ {
			if bestP%cand == 0 && delH[cand] >= minThresh && delH[bestP] < delH[cand]*1.05 {
				bestP = cand
				bestVal = delH[cand]
				break
			}
		}
	}

	if bestP == 0 || bestVal < minThresh {
		return FileProbeResult{
			Spec:     TransformSpec{ID: XformIdentity},
			H0:       h0,
			R1:       r1,
			BestP:    bestP,
			BestDelH: bestVal,
		}
	}

	// Map detected fundamental period to transform:
	// p == 2 => XformStride2; p >= 3 => XformColumnar(p)
	if bestP == 2 {
		return FileProbeResult{
			Spec:     TransformSpec{ID: XformStride2},
			H0:       h0,
			R1:       r1,
			BestP:    2,
			BestDelH: bestVal,
		}
	}
	return FileProbeResult{
		Spec:     TransformSpec{ID: XformColumnar, Param: uint8(bestP)},
		H0:       h0,
		R1:       r1,
		BestP:    bestP,
		BestDelH: bestVal,
	}
}

func entropyFromHist(hist *[256]uint32, total int) float64 {
	if total <= 0 {
		return 0
	}
	inv := 1.0 / float64(total)
	var h float64
	for i := 0; i < 256; i++ {
		c := hist[i]
		if c > 0 {
			p := float64(c) * inv
			h -= p * math.Log2(p)
		}
	}
	return h
}
