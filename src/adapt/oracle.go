package adapt

import (
	"math"
	"time"
)

// OracleReport summarizes offline Oracle vs Controller regret on a sequence of chunks.
type OracleReport struct {
	Chunks          int
	OracleTotalSec  float64
	CtrlTotalSec    float64
	RegretPct       float64
	OracleWireBytes int64
	CtrlWireBytes   int64
}

// EvaluateOracleRegret measures normalized regret of ctrl against a per-chunk
// omniscient Oracle that knows the exact compressed size and encode speed of
// every eligible codec on every chunk at true bandwidth bwMbps.
func EvaluateOracleRegret(chunks [][]byte, cfg Config, bwMbps float64, wEnc, wDec int) OracleReport {
	bEff := bwMbps * 1_000_000.0 / 8.0
	cm := NewCostModel(wEnc, wDec)

	// Configure controller with exact bandwidth if T2=off, or feed realistic simulated writes if T2=on
	cfgCopy := cfg
	cfgCopy.FixedBWMbps = bwMbps
	ctrl := NewController(cfgCopy, wEnc, wDec, bwMbps >= 100, 10*time.Millisecond)
	defer ctrl.Close()

	scratch := NewWorkerScratch()
	var tmpBuf []byte
	cands := EligibleCodecs(bEff)

	var rep OracleReport
	rep.Chunks = len(chunks)
	simNow := time.Now()

	for i, ch := range chunks {
		off := int64(i * DefaultChunkSize)

		// 1. Evaluate omniscient Oracle across all eligible codecs on this chunk
		bestRate := -1.0
		bestOutBytes := len(ch) + 1
		for _, cid := range cands {
			t0 := time.Now()
			out, err := EncodeTo(tmpBuf[:0], ch, cid)
			dt := time.Since(t0).Seconds()
			if err != nil {
				continue
			}
			tmpBuf = out
			r := float64(len(out)) / math.Max(float64(len(ch)), 1.0)
			vEnc := DefaultPriors[cid].EncBps
			if cid != CodecRaw && dt > 0 {
				vEnc = float64(len(ch)) / dt
			}
			var snap BucketSnapshot
			snap.Ratio[cid] = r
			snap.EncBps[cid] = vEnc
			snap.DecBps[cid] = DefaultPriors[cid].DecBps
			rate := cm.EffectiveRate(cid, snap, bEff)
			if rate > bestRate {
				bestRate = rate
				bestOutBytes = len(out) + 1
			}
		}
		rep.OracleTotalSec += float64(len(ch)) / bestRate
		rep.OracleWireBytes += int64(bestOutBytes)

		// 2. Run actual controller on this chunk
		frame, dec, err := ctrl.ProcessChunkInto(scratch, ch, off)
		if err != nil {
			continue
		}
		// Compute actual bottleneck time of controller's chosen codec
		rChosen := float64(len(frame)) / math.Max(float64(len(ch)), 1.0)
		vEncChosen := DefaultPriors[dec.Codec].EncBps
		if dec.Codec != CodecRaw && dec.EncUsec > 0 {
			vEncChosen = float64(len(ch)) / (dec.EncUsec / 1e6)
		}
		var snapC BucketSnapshot
		snapC.Ratio[dec.Codec] = rChosen
		snapC.EncBps[dec.Codec] = vEncChosen
		snapC.DecBps[dec.Codec] = DefaultPriors[dec.Codec].DecBps
		ctrlRate := cm.EffectiveRate(dec.Codec, snapC, bEff)
		rep.CtrlTotalSec += float64(len(ch)) / ctrlRate
		rep.CtrlWireBytes += int64(len(frame))

		// Simulate wire write feedback into T2
		if cfgCopy.EnableT2 && ctrl.net != nil {
			writeDur := time.Duration((float64(len(frame)) / bEff) * float64(time.Second))
			simNow = simNow.Add(writeDur)
			ctrl.net.RecordWriteAt(i%wEnc, len(frame), writeDur, simNow)
		}
	}

	if rep.OracleTotalSec > 0 {
		rep.RegretPct = ((rep.CtrlTotalSec - rep.OracleTotalSec) / rep.OracleTotalSec) * 100.0
	}
	return rep
}
