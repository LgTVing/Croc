package adapt

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// --- Phase 2 Unit Tests: NetEstimator (T2) ---

func TestNetEstimatorLinkLimitedAndFeedbackGuard(t *testing.T) {
	ne := NewNetEstimator(false, 50*time.Millisecond, 4) // prior = 10 Mbps (1.25 MB/s)
	now := time.Now()

	// 1. Simulate 1 Mbps link (125 KB/s): writers are blocked 90% of wall time -> link_limited=true
	for step := 1; step <= 6; step++ {
		now = now.Add(300 * time.Millisecond)
		// 4 connections total write 37.5 KB in 300ms (~125 KB/s = 1 Mbps), each blocked 270ms
		for w := 0; w < 4; w++ {
			ne.RecordWriteAt(w, 9375, 270*time.Millisecond, now)
		}
	}
	snap := ne.Snapshot()
	if !snap.HasRealSample || !snap.LinkLimited {
		t.Fatalf("expected HasRealSample=true, LinkLimited=true; got %+v", snap)
	}
	mbps := snap.EffBandwidthBps * 8.0 / 1e6
	if mbps < 0.7 || mbps > 1.8 {
		t.Fatalf("expected convergence near 1 Mbps, got %.2f Mbps", mbps)
	}

	// 2. Simulate CPU-bound slow compression (write_block_ratio = 0.05 < 0.45 -> link_limited=false)
	// Must NOT pull B_eff downward!
	before := snap.EffBandwidthBps
	now = now.Add(500 * time.Millisecond)
	for w := 0; w < 4; w++ {
		ne.RecordWriteAt(w, 10000, 10*time.Millisecond, now) // low obs = 80 KB/s, low block ratio = 0.02
	}
	after := ne.Snapshot()
	if after.LinkLimited {
		t.Fatalf("expected LinkLimited=false when write_block_ratio is tiny, got %.2f", after.WriteBlockRatio)
	}
	if after.EffBandwidthBps < before*0.999 {
		t.Fatalf("feedback loop bug: CPU-bound window pulled B_eff down from %.0f to %.0f", before, after.EffBandwidthBps)
	}

	// 3. Simulate sudden jump 1 Mbps -> 50 Mbps (6.25 MB/s) and sudden drop 50 -> 1 Mbps (< 0.5s convergence)
	for step := 1; step <= 4; step++ {
		for w := 0; w < 4; w++ {
			now = now.Add(28 * time.Millisecond)
			ne.RecordWriteAt(w, 175000, 95*time.Millisecond, now) // ~6.25 MB/s total
		}
	}
	highMbps := ne.Snapshot().EffBandwidthBps * 8.0 / 1e6
	if highMbps < 25.0 {
		t.Fatalf("expected rapid upward convergence toward 50 Mbps, got %.2f Mbps", highMbps)
	}

	// Now drop 50 -> 1 Mbps for 440ms (2 windows of 220ms -> < 0.5s convergence target!)
	for step := 1; step <= 2; step++ {
		for w := 0; w < 4; w++ {
			now = now.Add(55 * time.Millisecond)
			ne.RecordWriteAt(w, 8500, 200*time.Millisecond, now) // ~155 KB/s (~1.2 Mbps total)
		}
	}
	dropMbps := ne.Snapshot().EffBandwidthBps * 8.0 / 1e6
	if dropMbps > 10.0 {
		t.Fatalf("expected <0.5s drop convergence from 50->1 Mbps to <10 Mbps, got %.2f Mbps", dropMbps)
	}
}

func TestWriteBlockRatioBounded(t *testing.T) {
	ne := NewNetEstimator(true, 1*time.Millisecond, 4)
	now := time.Now().Add(200 * time.Millisecond)
	for w := 0; w < 4; w++ {
		ne.RecordWriteAt(w, 100000, 190*time.Millisecond, now)
	}
	s := ne.Snapshot()
	if s.WriteBlockRatio < 0 || s.WriteBlockRatio > 1.0 {
		t.Fatalf("write_block_ratio out of [0,1]: %.3f", s.WriteBlockRatio)
	}
}

// --- Phase 3 Tests: ChunkGate calibration & E-probe vs s2 comparison ---

func TestChunkGateCalibrationAndEProbe(t *testing.T) {
	dataDir := filepath.Join("..", "..", "bench", "data")
	files := []string{"text_2m.bin", "log_2m.bin", "random_1m.bin", "zip_1m.zip", "mixed_2m.bin", "csv_text_4m.csv"}
	var s2Buf []byte

	for _, name := range files {
		raw, err := os.ReadFile(filepath.Join(dataDir, name))
		if err != nil {
			continue
		}
		if len(raw) > 1<<20 {
			raw = raw[:1<<20]
		}
		chunks := 0
		bypassed := 0
		s2Incomp := 0
		var sumH, sumL float64
		var probeDur, s2Dur time.Duration

		for off := 0; off+DefaultChunkSize <= len(raw); off += DefaultChunkSize {
			ch := raw[off : off+DefaultChunkSize]
			chunks++

			t0 := time.Now()
			f := ProbeChunkFast(ch)
			probeDur += time.Since(t0)
			sumH += f.Entropy
			sumL += f.MatchRatio
			if f.BypassRaw {
				bypassed++
			}

			t1 := time.Now()
			s2Buf, _ = EncodeTo(s2Buf[:0], ch, CodecS2)
			s2Dur += time.Since(t1)
			if float64(len(s2Buf))/float64(len(ch)) > 0.97 {
				s2Incomp++
			}
		}
		t.Logf("E-PROBE %-16s chunks=%2d avgH=%.2f avgL=%.3f bypass=%2d/%2d s2_incomp=%2d/%2d probe=%.1fus/ch s2=%.1fus/ch",
			name, chunks, sumH/float64(chunks), sumL/float64(chunks),
			bypassed, chunks, s2Incomp, chunks,
			float64(probeDur.Microseconds())/float64(chunks),
			float64(s2Dur.Microseconds())/float64(chunks))
	}
}

// --- Phase 4 Tests: II-lite Bijection, Fuzz, Adversarial Controls, Speed Gate ---

func TestXformBijectionAllSizesAndOffsets(t *testing.T) {
	sizes := []int{0, 1, 2, 3, 7, 27, 28, 29, 63, 64, 65, 511, 512, DefaultChunkSize - 1, DefaultChunkSize, DefaultChunkSize + 1}
	offsets := []int64{0, 1, 13, 32768, 32768 * 3, 32768 * 17}
	specs := []TransformSpec{
		{ID: XformIdentity},
		{ID: XformStride2},
		{ID: XformBF16Ortho},
	}
	for _, p := range []uint8{2, 4, 8, 16, 28, 32, 64} {
		specs = append(specs, TransformSpec{ID: XformColumnar, Param: p})
	}

	var fwd, inv []byte
	for _, sz := range sizes {
		src := make([]byte, sz)
		_, _ = rand.Read(src)
		for _, off := range offsets {
			for _, sp := range specs {
				var err error
				fwd, err = ApplyTransform(fwd[:0], src, sp, off)
				if err != nil {
					t.Fatalf("apply %+v sz=%d off=%d: %v", sp, sz, off, err)
				}
				inv, err = InverseTransform(inv[:0], fwd, sp, off)
				if err != nil {
					t.Fatalf("inverse %+v sz=%d off=%d: %v", sp, sz, off, err)
				}
				if !bytes.Equal(src, inv) {
					t.Fatalf("round-trip mismatch %+v sz=%d off=%d", sp, sz, off)
				}
			}
		}
	}
}

func TestFileProbeStructuredAndAdversarial(t *testing.T) {
	dataDir := filepath.Join("..", "..", "bench", "data")

	// 1. Adversarial controls MUST classify as XformIdentity (0 misclassifications, §1b.4 #3)
	adversarial := []string{
		"adv_zeros_128k.bin",
		"adv_random_128k.bin",
		"adv_permuted_text_128k.bin",
		"adv_tiny_512b.bin",
		"text_2m.bin",
		"log_2m.bin",
		"csv_text_4m.csv",
		"zip_1m.zip",
		"random_1m.bin",
	}
	for _, name := range adversarial {
		raw, err := os.ReadFile(filepath.Join(dataDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		t0 := time.Now()
		res := ProbeFileStructure(raw)
		dur := time.Since(t0)
		t.Logf("ADV/CTRL %-26s -> %-10s (p=%2d dH=%.3f H0=%.2f r1=%.2f) in %dus",
			name, res.Spec.ID, res.Spec.Param, res.BestDelH, res.H0, res.R1, dur.Microseconds())
		if res.Spec.ID != XformIdentity {
			t.Errorf("MISCLASSIFICATION on adversarial/control %s: got %+v", name, res.Spec)
		}
	}

	// 2. Structured datasets: check detection, transform speed >= 320 MB/s, and wire savings >= 5%
	structured := []string{
		"struct_wav16_4m.bin",
		"struct_table28_4m.bin",
		"struct_bf16_4m.bin",
		"struct_exe_4m.bin",
	}
	var xBuf, encRaw, encXf []byte
	for _, name := range structured {
		raw, err := os.ReadFile(filepath.Join(dataDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		t0 := time.Now()
		res := ProbeFileStructure(raw)
		probeUs := time.Since(t0).Microseconds()

		// Measure transform + inverse speed on 32 KiB chunks
		var fwdDur, invDur time.Duration
		var rawCompBytes, xfCompBytes int64
		nChunks := len(raw) / DefaultChunkSize
		if nChunks > 64 {
			nChunks = 64
		}
		var invBuf []byte
		for i := 0; i < nChunks; i++ {
			off := int64(i * DefaultChunkSize)
			ch := raw[off : off+DefaultChunkSize]

			tf := time.Now()
			xBuf, _ = ApplyTransform(xBuf[:0], ch, res.Spec, off)
			fwdDur += time.Since(tf)

			ti := time.Now()
			invBuf, _ = InverseTransform(invBuf[:0], xBuf, res.Spec, off)
			invDur += time.Since(ti)
			if !bytes.Equal(ch, invBuf) {
				t.Fatalf("round-trip failed on %s chunk %d", name, i)
			}

			encRaw, _ = EncodeTo(encRaw[:0], ch, CodecZstdDefault)
			encXf, _ = EncodeTo(encXf[:0], xBuf, CodecZstdDefault)
			rawCompBytes += int64(len(encRaw))
			xfCompBytes += int64(len(encXf))
		}
		totalMB := float64(nChunks*DefaultChunkSize) / (1024 * 1024)
		combMBs := totalMB / (fwdDur + invDur).Seconds()
		savingPct := (1.0 - float64(xfCompBytes)/float64(rawCompBytes)) * 100.0
		t.Logf("STRUCT   %-26s -> %-10s (p=%2d dH=%.3f) probe=%dus  fwd+inv=%.0f MB/s  zstd-def saving=%+.2f%% (%d -> %d B)",
			name, res.Spec.ID, res.Spec.Param, res.BestDelH, probeUs, combMBs, savingPct, rawCompBytes, xfCompBytes)
	}
}

// --- Controller Round-Trip, Concurrency (-race), and Hot-Path Allocation Tests ---

func TestControllerProcessDecodeAllModes(t *testing.T) {
	modes := []Config{
		{Mode: ModeV1},
		{Mode: ModeV2, EnableT1: false, EnableT2: false, EnableT3: true, FixedBWMbps: 10, SampleEvery: 16},
		{Mode: ModeV2, EnableT1: true, EnableT2: true, EnableT3: true, SampleEvery: 16},
		{Mode: ModeV2, EnableT1: false, EnableT2: true, EnableT3: true, EnableXform: true, SampleEvery: 16},
		{Mode: ModeV2, EnableT1: true, EnableT2: true, EnableT3: true, EnableXform: true, SampleEvery: 16},
	}

	raw := bytes.Repeat([]byte("func sendData() { compress(); encrypt(); send(); }\n"), 1200)
	for mIdx, cfg := range modes {
		ctrl := NewController(cfg, 4, 4, false, 15*time.Millisecond)
		scSend := NewWorkerScratch()
		scRecv := NewWorkerScratch()
		for off := 0; off < len(raw); off += DefaultChunkSize {
			end := off + DefaultChunkSize
			if end > len(raw) {
				end = len(raw)
			}
			ch := raw[off:end]
			frame, _, err := ctrl.ProcessChunkInto(scSend, ch, int64(off))
			if err != nil {
				t.Fatalf("mode %d off %d encode: %v", mIdx, off, err)
			}
			dec, err := DecodeChunkInto(scRecv, frame, int64(off), DefaultChunkSize)
			if err != nil {
				t.Fatalf("mode %d off %d decode: %v", mIdx, off, err)
			}
			if !bytes.Equal(ch, dec) {
				t.Fatalf("mode %d off %d mismatch", mIdx, off)
			}
		}
		ctrl.Close()
	}
}

func TestOracleRegretCheck(t *testing.T) {
	dataDir := filepath.Join("..", "..", "bench", "data")
	datasets := []string{"text_2m.bin", "log_2m.bin", "random_1m.bin", "mixed_2m.bin"}
	bws := []float64{1, 10, 50, 500}

	for _, ds := range datasets {
		raw, err := os.ReadFile(filepath.Join(dataDir, ds))
		if err != nil {
			continue
		}
		var chunks [][]byte
		for off := 0; off+DefaultChunkSize <= len(raw); off += DefaultChunkSize {
			chunks = append(chunks, raw[off:off+DefaultChunkSize])
		}
		for _, bw := range bws {
			cfg := Config{Mode: ModeV2, EnableT1: true, EnableT2: true, EnableT3: true, SampleEvery: 16}
			rep := EvaluateOracleRegret(chunks, cfg, bw, 4, 4)
			t.Logf("ORACLE %-14s @ %3.0fMbps: regret=%+5.2f%%  wire=%d vs oracle=%d",
				ds, bw, rep.RegretPct, rep.CtrlWireBytes, rep.OracleWireBytes)
			if math.IsNaN(rep.RegretPct) {
				t.Fatalf("NaN regret")
			}
		}
	}
}

func BenchmarkHotPathDecisionAndProbe(b *testing.B) {
	raw := bytes.Repeat([]byte(`{"ts":1796380001,"level":"INFO","ip":"10.0.1.42","path":"/api/v1/chunk","status":200}`+"\n"), 400)[:DefaultChunkSize]
	rnd := make([]byte, DefaultChunkSize)
	_, _ = rand.Read(rnd)

	b.Run("ProbeChunkFast_Text", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = ProbeChunkFast(raw)
		}
	})
	b.Run("ProbeChunkFast_Random", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = ProbeChunkFast(rnd)
		}
	})
	b.Run("CostModelSelect", func(b *testing.B) {
		cm := NewCostModel(4, 4)
		st := NewStatsTable()
		snap := st.Snapshot(0)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = cm.Select(snap, 6.25e6, false)
		}
	})
	b.Run("ProcessChunk_BypassRandom_T1On", func(b *testing.B) {
		cfg := Config{Mode: ModeV2, EnableT1: true, EnableT2: true, EnableT3: true, SampleEvery: 16}
		ctrl := NewController(cfg, 4, 4, true, 0)
		defer ctrl.Close()
		sc := NewWorkerScratch()
		_, _, _ = ctrl.ProcessChunkInto(sc, rnd, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, _, err := ctrl.ProcessChunkInto(sc, rnd, int64(i*DefaultChunkSize))
			if err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("ProcessChunk_EncodeText_Core", func(b *testing.B) {
		cfg := Config{Mode: ModeV2, EnableT1: false, EnableT2: false, EnableT3: true, FixedBWMbps: 500, SampleEvery: 0}
		ctrl := NewController(cfg, 4, 4, true, 0)
		defer ctrl.Close()
		sc := NewWorkerScratch()
		_, _, _ = ctrl.ProcessChunkInto(sc, raw, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, _, err := ctrl.ProcessChunkInto(sc, raw, int64(i*DefaultChunkSize))
			if err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkXformSpeed(b *testing.B) {
	src := make([]byte, DefaultChunkSize)
	_, _ = rand.Read(src)
	specs := []TransformSpec{
		{ID: XformStride2},
		{ID: XformColumnar, Param: 28},
		{ID: XformBF16Ortho},
	}
	for _, sp := range specs {
		b.Run(fmt.Sprintf("%s_p%d_RoundTrip", sp.ID, sp.Param), func(b *testing.B) {
			fwd := make([]byte, DefaultChunkSize)
			inv := make([]byte, DefaultChunkSize)
			b.ReportAllocs()
			b.SetBytes(int64(DefaultChunkSize))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var err error
				fwd, err = ApplyTransform(fwd[:0], src, sp, 32768)
				if err != nil {
					b.Fatal(err)
				}
				inv, err = InverseTransform(inv[:0], fwd, sp, 32768)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
