package adapt

import (
	"encoding/csv"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// FeatureV2 is negotiated via SenderInfo.Features and echoed in RemoteFileRequest.Features.
	FeatureV2 = "adaptive-compression-v2"
	// FeatureV1 is used exclusively for ablation #2 (croc-v1).
	FeatureV1 = "adaptive-compression-v1"

	regionSizeBytes = 4 << 20 // 4 MiB hysteresis region for II-lite (agent.md §1b.5)
	mdlGateChunks   = 4       // K=4 in-flight MDL gate chunks per region (Phase 4.4)
)

// WorkerScratch holds per-goroutine reusable buffers so ProcessChunkInto runs
// with 0 heap allocations on the hot path (agent.md §0.8).
type WorkerScratch struct {
	XformBuf []byte
	EncBuf   []byte
	AltBuf   []byte
	FrameBuf []byte
	DecBuf   []byte
}

func NewWorkerScratch() *WorkerScratch {
	return &WorkerScratch{
		XformBuf: make([]byte, 0, DefaultChunkSize),
		EncBuf:   make([]byte, 0, DefaultChunkSize+4096),
		AltBuf:   make([]byte, 0, DefaultChunkSize+4096),
		FrameBuf: make([]byte, 0, 8+3+DefaultChunkSize+4096),
		DecBuf:   make([]byte, 0, DefaultChunkSize+4096),
	}
}

// ChunkDecision summarizes the encoding choice made for a chunk (for logging/tests).
type ChunkDecision struct {
	Offset     int64
	RawBytes   int
	OutBytes   int
	Codec      CodecID
	Xform      TransformSpec
	Bucket     int
	Entropy    float64
	MatchRatio float64
	BEffMbps   float64
	EncUsec    float64
	Bypassed   bool
}

type regionState struct {
	mu             sync.Mutex
	regionID       int64
	probed         bool
	candidate      TransformSpec
	decided        bool
	active         TransformSpec
	mdlCount       int
	mdlRawCompSum  int64
	mdlXfCompSum   int64
}

// v1State faithfully models adaptive v1 from bao-cao-benchmark.docx & Chat.txt:
// 4 choices (raw, huffman, s2, zstd-default), sliding-window step=1 based on
// per-chunk write timing.
type v1State struct {
	mu      sync.Mutex
	ratio   [NumCodecs]float64
	encBps  [NumCodecs]float64
	bwBps   float64
	nextIdx int
	chosen  CodecID
	chunks  int
}

// Controller coordinates T1 (ChunkGate), T2 (NetEstimator), T3 (CostModel),
// and Phase 4 (II-lite FileProbe + reversible transforms) for one file transfer.
type Controller struct {
	cfg      Config
	stats    *StatsTable
	cm       *CostModel
	net      *NetEstimator
	chunkSeq atomic.Uint64
	rrSeq    atomic.Uint64

	// II-lite per-region state (atomic fast-path for decided region)
	region          regionState
	fastRegionID    atomic.Int64
	fastRegionSpec  atomic.Uint32 // packed: (decided<<16)|(id<<8)|param
	filePrefixMu    sync.Mutex
	filePrefixReady bool

	v1 *v1State

	logMu     sync.Mutex
	logFile   *os.File
	logWriter *csv.Writer
}

// NewController creates a transfer controller for the sender.
func NewController(cfg Config, wEnc, wDec int, isLocal bool, handshakeRTT time.Duration) *Controller {
	var ne *NetEstimator
	if cfg.EnableT2 && cfg.Mode == ModeV2 {
		ne = NewNetEstimator(isLocal, handshakeRTT, wEnc)
	} else {
		ne = NewFixedNetEstimator(cfg.FixedBWMbps, wEnc)
	}

	ctrl := &Controller{
		cfg:   cfg,
		stats: NewStatsTable(),
		cm:    NewCostModel(wEnc, wDec),
		net:   ne,
	}
	ctrl.fastRegionID.Store(-1)
	ctrl.region.regionID = -1

	if cfg.Mode == ModeV1 {
		ctrl.v1 = &v1State{
			bwBps:  50.0 * 1_000_000.0 / 8.0, // optimistic initial assumption (reproducing v1)
			chosen: CodecS2,
		}
		for c := 0; c < NumCodecs; c++ {
			ctrl.v1.ratio[c] = DefaultPriors[c].Ratio
			ctrl.v1.encBps[c] = DefaultPriors[c].EncBps
		}
	}

	if cfg.LogChunks && cfg.LogFile != "" {
		if f, err := os.Create(cfg.LogFile); err == nil {
			ctrl.logFile = f
			ctrl.logWriter = csv.NewWriter(f)
			_ = ctrl.logWriter.Write([]string{
				"seq", "offset", "raw_bytes", "out_bytes", "codec", "xform", "param",
				"bucket", "entropy", "match_ratio", "beff_mbps", "enc_us", "bypassed",
			})
			ctrl.logWriter.Flush()
		}
	}

	return ctrl
}

// Close flushes and closes any optional CSV decision log.
func (c *Controller) Close() {
	c.logMu.Lock()
	if c.logWriter != nil {
		c.logWriter.Flush()
	}
	if c.logFile != nil {
		_ = c.logFile.Close()
		c.logFile = nil
	}
	c.logMu.Unlock()
}

// SeedFilePrefix optionally pre-probes the first <= 16 KiB of the file for
// II-lite (Phase 4.2) before chunk workers start, matching GPX's per-file probe.
func (c *Controller) SeedFilePrefix(prefix []byte) FileProbeResult {
	if !c.cfg.EnableXform || c.cfg.Mode != ModeV2 {
		return FileProbeResult{Spec: TransformSpec{ID: XformIdentity}}
	}
	res := ProbeFileStructure(prefix)
	c.region.mu.Lock()
	c.region.regionID = 0
	c.region.probed = true
	c.region.candidate = res.Spec
	if res.Spec.ID == XformIdentity {
		c.region.decided = true
		c.region.active = res.Spec
		c.fastRegionID.Store(0)
		c.fastRegionSpec.Store(packRegionSpec(true, res.Spec))
	} else {
		c.region.decided = false
		c.region.mdlCount = 0
		c.region.mdlRawCompSum = 0
		c.region.mdlXfCompSum = 0
		c.fastRegionID.Store(0)
		c.fastRegionSpec.Store(packRegionSpec(false, res.Spec))
	}
	c.region.mu.Unlock()
	return res
}

func packRegionSpec(decided bool, spec TransformSpec) uint32 {
	var d uint32
	if decided {
		d = 1
	}
	return (d << 16) | (uint32(spec.ID) << 8) | uint32(spec.Param)
}

func unpackRegionSpec(v uint32) (decided bool, spec TransformSpec) {
	decided = ((v >> 16) & 1) == 1
	spec = TransformSpec{
		ID:    TransformID((v >> 8) & 0xFF),
		Param: uint8(v & 0xFF),
	}
	return
}

// RecordWrite feeds socket write timing back into T2 (or v1 estimator).
func (c *Controller) RecordWrite(workerID int, wireBytes int, writeDur time.Duration) {
	if c.cfg.Mode == ModeV1 && c.v1 != nil {
		// Reproduces v1's per-chunk write-time estimation (which overestimates BW on
		// small files absorbed by the TCP send buffer).
		if wireBytes > 0 && writeDur > 0 {
			obs := float64(wireBytes) / writeDur.Seconds()
			c.v1.mu.Lock()
			c.v1.bwBps = 0.7*c.v1.bwBps + 0.3*obs
			c.v1.mu.Unlock()
		}
		return
	}
	if c.cfg.EnableT2 && c.net != nil {
		c.net.RecordWrite(workerID, wireBytes, writeDur)
	}
}

// NetSnapshot returns the current T2 network estimate.
func (c *Controller) NetSnapshot() NetSnapshot {
	if c.net == nil {
		return NetSnapshot{}
	}
	return c.net.Snapshot()
}

// ProcessChunkInto encodes raw chunk bytes (at fileOffset) into dstFrame,
// writing [CodecID]([TransformID][Param])[encodedPayload] and returning the
// framed slice + decision metadata. Reuses scratch buffers for 0 heap allocs/op.
func (c *Controller) ProcessChunkInto(scratch *WorkerScratch, raw []byte, fileOffset int64) ([]byte, ChunkDecision, error) {
	seq := c.chunkSeq.Add(1)

	if c.cfg.Mode == ModeV1 {
		return c.processV1(scratch, raw, fileOffset, seq)
	}
	return c.processV2(scratch, raw, fileOffset, seq)
}

func (c *Controller) processV1(scratch *WorkerScratch, raw []byte, fileOffset int64, seq uint64) ([]byte, ChunkDecision, error) {
	v1Codecs := [4]CodecID{CodecRaw, CodecHuffman, CodecS2, CodecZstdDefault}

	c.v1.mu.Lock()
	chosen := c.v1.chosen
	bw := c.v1.bwBps
	// Refresh one alternative codec periodically so v1 tracks changing chunks
	probeAlt := (c.v1.chunks % 4) == 0
	altCodec := v1Codecs[c.v1.nextIdx%len(v1Codecs)]
	c.v1.nextIdx++
	c.v1.chunks++
	c.v1.mu.Unlock()

	t0 := time.Now()
	enc, err := EncodeTo(scratch.EncBuf[:0], raw, chosen)
	encDur := time.Since(t0).Seconds()
	if err != nil {
		return nil, ChunkDecision{}, err
	}
	scratch.EncBuf = enc

	// Fallback if compression didn't help
	sentCodec := chosen
	sentPayload := enc
	if chosen != CodecRaw && len(enc) >= len(raw)-64 {
		sentCodec = CodecRaw
		sentPayload = raw
	}

	c.v1.mu.Lock()
	r := float64(len(enc)) / math.Max(float64(len(raw)), 1.0)
	c.v1.ratio[chosen] = 0.5*c.v1.ratio[chosen] + 0.5*r
	if chosen != CodecRaw && encDur > 0 {
		c.v1.encBps[chosen] = 0.5*c.v1.encBps[chosen] + 0.5*(float64(len(raw))/encDur)
	}
	c.v1.mu.Unlock()

	if probeAlt && altCodec != chosen {
		ta := time.Now()
		altEnc, aerr := EncodeTo(scratch.AltBuf[:0], raw, altCodec)
		altDur := time.Since(ta).Seconds()
		if aerr == nil {
			scratch.AltBuf = altEnc
			ar := float64(len(altEnc)) / math.Max(float64(len(raw)), 1.0)
			c.v1.mu.Lock()
			c.v1.ratio[altCodec] = 0.5*c.v1.ratio[altCodec] + 0.5*ar
			if altCodec != CodecRaw && altDur > 0 {
				c.v1.encBps[altCodec] = 0.5*c.v1.encBps[altCodec] + 0.5*(float64(len(raw))/altDur)
			}
			c.v1.mu.Unlock()
		}
	}

	// v1 decision for next chunk: minimize T_enc + T_wire
	c.v1.mu.Lock()
	bestC := CodecRaw
	bestT := float64(len(raw)) / math.Max(bw, 1000.0)
	for _, cand := range v1Codecs {
		if cand == CodecRaw {
			continue
		}
		tEnc := float64(len(raw)) / math.Max(c.v1.encBps[cand], 1e6)
		tWire := (float64(len(raw)) * c.v1.ratio[cand]) / math.Max(bw, 1000.0)
		if tEnc+tWire < bestT {
			bestT = tEnc + tWire
			bestC = cand
		}
	}
	c.v1.chosen = bestC
	c.v1.mu.Unlock()

	frame := packFrame(scratch.FrameBuf[:0], sentCodec, TransformSpec{ID: XformIdentity}, sentPayload)
	scratch.FrameBuf = frame
	dec := ChunkDecision{
		Offset:   fileOffset,
		RawBytes: len(raw),
		OutBytes: len(frame),
		Codec:    sentCodec,
		BEffMbps: bw * 8.0 / 1e6,
		EncUsec:  encDur * 1e6,
	}
	c.maybeLog(seq, dec)
	return frame, dec, nil
}

func (c *Controller) processV2(scratch *WorkerScratch, raw []byte, fileOffset int64, seq uint64) ([]byte, ChunkDecision, error) {
	// Forced codec mode (micro-benchmark / Oracle)
	if c.cfg.HasForce {
		t0 := time.Now()
		enc, err := EncodeTo(scratch.EncBuf[:0], raw, c.cfg.ForceCodec)
		encDur := time.Since(t0).Seconds()
		if err != nil {
			return nil, ChunkDecision{}, err
		}
		scratch.EncBuf = enc
		frame := packFrame(scratch.FrameBuf[:0], c.cfg.ForceCodec, TransformSpec{ID: XformIdentity}, enc)
		scratch.FrameBuf = frame
		dec := ChunkDecision{
			Offset:   fileOffset,
			RawBytes: len(raw),
			OutBytes: len(frame),
			Codec:    c.cfg.ForceCodec,
			EncUsec:  encDur * 1e6,
		}
		c.maybeLog(seq, dec)
		return frame, dec, nil
	}

	// --- Optional II-lite region transform (Phase 4) ---
	var xformSpec TransformSpec
	mdlProbing := false
	if c.cfg.EnableXform && len(raw) >= 1024 {
		xformSpec, mdlProbing = c.resolveRegionTransform(raw, fileOffset)
	}

	// --- Optional T1 ChunkGate (Phase 3) ---
	var feat ProbeFeatures
	bucket := 0
	if c.cfg.EnableT1 {
		feat = ProbeChunkFast(raw)
		if feat.BypassRaw {
			frame := packFrame(scratch.FrameBuf[:0], CodecRaw, TransformSpec{ID: XformIdentity}, raw)
			scratch.FrameBuf = frame
			netSnap := c.net.Snapshot()
			dec := ChunkDecision{
				Offset:     fileOffset,
				RawBytes:   len(raw),
				OutBytes:   len(frame),
				Codec:      CodecRaw,
				Bucket:     feat.Bucket,
				Entropy:    feat.Entropy,
				MatchRatio: feat.MatchRatio,
				BEffMbps:   netSnap.EffBandwidthBps * 8.0 / 1e6,
				Bypassed:   true,
			}
			c.maybeLog(seq, dec)
			return frame, dec, nil
		}
		bucket = feat.Bucket // 0..11
	}

	// Bucket incorporates xform dimension when II-lite is active (agent.md §1b.5)
	if xformSpec.ID != XformIdentity {
		bucket = int(xformSpec.ID)*12 + bucket
		if bucket >= MaxBuckets {
			bucket = MaxBuckets - 1
		}
	}

	// --- T2 Network Snapshot (lock-free atomic load) ---
	netSnap := c.net.Snapshot()
	bEff := netSnap.EffBandwidthBps
	coldStart := !netSnap.HasRealSample

	// --- T3 Codec Selection ---
	var chosen CodecID
	if c.cfg.EnableT3 {
		snap := c.stats.Snapshot(bucket)
		chosen, _ = c.cm.Select(snap, bEff, coldStart)
	} else {
		chosen = SelectRuleBased(bEff, false)
	}

	// Apply II-lite transform if active (or in MDL probe)
	var encodeInput []byte = raw
	var xformDur float64
	if xformSpec.ID != XformIdentity {
		tx := time.Now()
		xf, err := ApplyTransform(scratch.XformBuf[:0], raw, xformSpec, fileOffset)
		xformDur = time.Since(tx).Seconds()
		if err != nil {
			xformSpec = TransformSpec{ID: XformIdentity}
		} else {
			scratch.XformBuf = xf
			encodeInput = xf
		}
	}

	// Encode with chosen codec
	t0 := time.Now()
	enc, err := EncodeTo(scratch.EncBuf[:0], encodeInput, chosen)
	encDur := time.Since(t0).Seconds() + xformDur
	if err != nil {
		return nil, ChunkDecision{}, err
	}
	scratch.EncBuf = enc

	// In-flight MDL gating for II-lite (Phase 4.4): compare with vs without transform on K=4 chunks
	sentXform := xformSpec
	sentCodec := chosen
	sentPayload := enc
	if mdlProbing && xformSpec.ID != XformIdentity && chosen != CodecRaw {
		rawEnc, rerr := EncodeTo(scratch.AltBuf[:0], raw, chosen)
		if rerr == nil {
			scratch.AltBuf = rawEnc
			c.recordMDLSample(fileOffset/regionSizeBytes, int64(len(rawEnc)), int64(len(enc)))
			if len(rawEnc) <= len(enc)+2 {
				// Raw (identity) was smaller on this chunk -> send identity
				sentXform = TransformSpec{ID: XformIdentity}
				sentPayload = rawEnc
			}
		}
	}

	// Safe fallback (§3.5): if compressed output doesn't save >= 64 bytes, send raw
	extraHdr := 0
	if sentXform.ID != XformIdentity {
		extraHdr = 2
	}
	if sentCodec != CodecRaw && len(sentPayload)+extraHdr >= len(raw)-64 {
		// Record true poor ratio for chosen codec BEFORE falling back to raw!
		rTrue := float64(len(enc)) / math.Max(float64(len(raw)), 1.0)
		if encDur > 0 {
			c.stats.Update(bucket, chosen, rTrue, float64(len(raw))/encDur)
		} else {
			c.stats.Update(bucket, chosen, rTrue, 0)
		}
		c.stats.SetLastBest(bucket, CodecRaw)
		sentCodec = CodecRaw
		sentXform = TransformSpec{ID: XformIdentity}
		sentPayload = raw
	} else {
		rTrue := float64(len(enc)) / math.Max(float64(len(raw)), 1.0)
		var encBps float64
		if chosen != CodecRaw && encDur > 0 {
			encBps = float64(len(raw)) / encDur
		}
		c.stats.Update(bucket, chosen, rTrue, encBps)
		c.stats.SetLastBest(bucket, chosen)
	}

	// Core minimal round-robin sampling (§2.6): every N=16 chunks, probe 1 alternative
	// codec to keep EMA ratios fresh for non-selected codecs (0 allocs via scratch.AltBuf).
	if c.cfg.EnableT3 && !mdlProbing && c.cfg.SampleEvery > 0 && (seq%uint64(c.cfg.SampleEvery) == 1) {
		cands := EligibleCodecs(bEff)
		// Pick next non-raw, non-chosen candidate
		idx := int(c.rrSeq.Add(1)) % len(cands)
		alt := cands[idx]
		if alt == CodecRaw || alt == chosen {
			alt = cands[(idx+1)%len(cands)]
		}
		if alt != CodecRaw && alt != chosen {
			ta := time.Now()
			altOut, aerr := EncodeTo(scratch.AltBuf[:0], encodeInput, alt)
			altDur := time.Since(ta).Seconds() + xformDur
			if aerr == nil {
				scratch.AltBuf = altOut
				ar := float64(len(altOut)) / math.Max(float64(len(raw)), 1.0)
				var aBps float64
				if altDur > 0 {
					aBps = float64(len(raw)) / altDur
				}
				c.stats.Update(bucket, alt, ar, aBps)
			}
		}
	}

	frame := packFrame(scratch.FrameBuf[:0], sentCodec, sentXform, sentPayload)
	scratch.FrameBuf = frame

	dec := ChunkDecision{
		Offset:     fileOffset,
		RawBytes:   len(raw),
		OutBytes:   len(frame),
		Codec:      sentCodec,
		Xform:      sentXform,
		Bucket:     bucket,
		Entropy:    feat.Entropy,
		MatchRatio: feat.MatchRatio,
		BEffMbps:   bEff * 8.0 / 1e6,
		EncUsec:    encDur * 1e6,
	}
	c.maybeLog(seq, dec)
	return frame, dec, nil
}

func (c *Controller) resolveRegionTransform(chunk []byte, fileOffset int64) (TransformSpec, bool) {
	regID := fileOffset / regionSizeBytes
	// Lock-free fast path when current region is already decided
	if c.fastRegionID.Load() == regID {
		decided, spec := unpackRegionSpec(c.fastRegionSpec.Load())
		if decided {
			return spec, false
		}
	}

	c.region.mu.Lock()
	defer c.region.mu.Unlock()
	if c.region.regionID != regID {
		res := ProbeFileStructure(chunk)
		c.region.regionID = regID
		c.region.probed = true
		c.region.candidate = res.Spec
		c.region.mdlCount = 0
		c.region.mdlRawCompSum = 0
		c.region.mdlXfCompSum = 0
		if res.Spec.ID == XformIdentity {
			c.region.decided = true
			c.region.active = res.Spec
		} else {
			c.region.decided = false
			c.region.active = res.Spec
		}
		c.fastRegionID.Store(regID)
		c.fastRegionSpec.Store(packRegionSpec(c.region.decided, c.region.active))
	}
	if c.region.decided {
		return c.region.active, false
	}
	return c.region.candidate, true
}

func (c *Controller) recordMDLSample(regID, rawCompBytes, xfCompBytes int64) {
	c.region.mu.Lock()
	defer c.region.mu.Unlock()
	if c.region.regionID != regID || c.region.decided {
		return
	}
	c.region.mdlCount++
	c.region.mdlRawCompSum += rawCompBytes
	c.region.mdlXfCompSum += xfCompBytes
	if c.region.mdlCount >= mdlGateChunks {
		c.region.decided = true
		// Keep transform only if saving >= 3% (Phase 4.4)
		if c.region.mdlXfCompSum*100 <= c.region.mdlRawCompSum*97 {
			c.region.active = c.region.candidate
		} else {
			c.region.active = TransformSpec{ID: XformIdentity}
		}
		c.fastRegionID.Store(regID)
		c.fastRegionSpec.Store(packRegionSpec(true, c.region.active))
	}
}

func packFrame(dst []byte, cid CodecID, xform TransformSpec, payload []byte) []byte {
	hdrLen := 1
	if xform.ID != XformIdentity {
		hdrLen = 3
	}
	total := hdrLen + len(payload)
	if cap(dst) < total {
		dst = make([]byte, total)
	} else {
		dst = dst[:total]
	}
	if xform.ID != XformIdentity {
		dst[0] = byte(cid | CodecTransformBit)
		dst[1] = byte(xform.ID)
		dst[2] = xform.Param
		copy(dst[3:], payload)
	} else {
		dst[0] = byte(cid & CodecMask)
		copy(dst[1:], payload)
	}
	return dst
}

// DecodeChunkInto decodes a framed chunk [CodecID]([TransformID][Param])[payload]
// back into original file bytes, enforcing maxSize and validating CodecID/TransformID
// per agent.md §3.2 and §3.3.
func DecodeChunkInto(scratch *WorkerScratch, frame []byte, fileOffset int64, maxSize int) ([]byte, error) {
	if len(frame) < 1 {
		return nil, errors.New("adapt: empty adaptive chunk frame")
	}
	hdr := CodecID(frame[0])
	cid := hdr & CodecMask
	hasXform := (hdr & CodecTransformBit) != 0

	var spec TransformSpec
	var payload []byte
	if hasXform {
		if len(frame) < 3 {
			return nil, errors.New("adapt: truncated transform header")
		}
		spec = TransformSpec{
			ID:    TransformID(frame[1]),
			Param: frame[2],
		}
		payload = frame[3:]
	} else {
		payload = frame[1:]
	}

	decoded, err := DecodeTo(scratch.DecBuf[:0], payload, cid, maxSize)
	if err != nil {
		return nil, err
	}
	scratch.DecBuf = decoded

	if !hasXform || spec.ID == XformIdentity {
		return decoded, nil
	}

	restored, err := InverseTransform(scratch.XformBuf[:0], decoded, spec, fileOffset)
	if err != nil {
		return nil, err
	}
	scratch.XformBuf = restored
	return restored, nil
}

func (c *Controller) maybeLog(seq uint64, d ChunkDecision) {
	if c.logWriter == nil {
		return
	}
	c.logMu.Lock()
	_ = c.logWriter.Write([]string{
		strconv.FormatUint(seq, 10),
		strconv.FormatInt(d.Offset, 10),
		strconv.Itoa(d.RawBytes),
		strconv.Itoa(d.OutBytes),
		d.Codec.String(),
		d.Xform.ID.String(),
		strconv.Itoa(int(d.Xform.Param)),
		strconv.Itoa(d.Bucket),
		fmt.Sprintf("%.3f", d.Entropy),
		fmt.Sprintf("%.3f", d.MatchRatio),
		fmt.Sprintf("%.2f", d.BEffMbps),
		fmt.Sprintf("%.1f", d.EncUsec),
		strconv.FormatBool(d.Bypassed),
	})
	if seq%64 == 0 {
		c.logWriter.Flush()
	}
	c.logMu.Unlock()
}
