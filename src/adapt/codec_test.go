package adapt

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/crypt"
)

func TestCodecRoundTripBoundaries(t *testing.T) {
	sizes := []int{0, 1, 7, 63, 64, 512, 4096, DefaultChunkSize - 1, DefaultChunkSize}
	codecs := []CodecID{CodecRaw, CodecS2, CodecZstdFast, CodecZstdDefault, CodecZstdBetter, CodecZstdBest, CodecHuffman}

	var dstEnc, dstDec []byte
	for _, sz := range sizes {
		patterns := [][]byte{
			bytes.Repeat([]byte("hello croc adaptive compression benchmark! "), (sz/43)+1)[:sz],
			make([]byte, sz), // all zeros
		}
		rnd := make([]byte, sz)
		_, _ = rand.Read(rnd)
		patterns = append(patterns, rnd)

		for pIdx, src := range patterns {
			for _, cid := range codecs {
				var err error
				dstEnc, err = EncodeTo(dstEnc[:0], src, cid)
				if err != nil {
					t.Fatalf("encode sz=%d pat=%d codec=%s: %v", sz, pIdx, cid, err)
				}
				dstDec, err = DecodeTo(dstDec[:0], dstEnc, cid, DefaultChunkSize)
				if err != nil {
					t.Fatalf("decode sz=%d pat=%d codec=%s: %v", sz, pIdx, cid, err)
				}
				if !bytes.Equal(src, dstDec) {
					t.Fatalf("round-trip mismatch sz=%d pat=%d codec=%s", sz, pIdx, cid)
				}
			}
		}
	}
}

func TestUnknownCodecAndMaxSize(t *testing.T) {
	if _, err := DecodeTo(nil, []byte{1, 2, 3}, CodecID(0x7E), DefaultChunkSize); err == nil {
		t.Fatal("expected error for unknown codec ID")
	}
	src := bytes.Repeat([]byte("A"), DefaultChunkSize)
	enc, err := EncodeTo(nil, src, CodecZstdFast)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeTo(nil, enc, CodecZstdFast, 1024); err == nil {
		t.Fatal("expected ErrDecompressedTooBig when decoded size > maxSize")
	}
}

func TestMeasureHostPriors(t *testing.T) {
	// Phase 1 micro-benchmark: measure real v_enc, v_dec, r, and v_crypt_enc/dec on this machine.
	dataDir := filepath.Join("..", "..", "bench", "data")
	sampleFiles := []struct {
		name string
		file string
	}{
		{"text", "text_2m.bin"},
		{"log", "log_2m.bin"},
		{"random", "random_1m.bin"},
		{"mixed", "mixed_2m.bin"},
	}

	// Measure AES-256-GCM throughput on 32 KiB chunks
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	aead, err := crypt.NewAESGCM(key)
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, DefaultChunkSize)
	_, _ = rand.Read(plain)
	var ct []byte
	const cryptIters = 2000
	t0 := time.Now()
	for i := 0; i < cryptIters; i++ {
		ct, err = crypt.EncryptAEADTo(ct, plain, aead)
		if err != nil {
			t.Fatal(err)
		}
	}
	encCryptMBs := (float64(cryptIters*DefaultChunkSize) / (1024 * 1024)) / time.Since(t0).Seconds()

	ctCopy := make([]byte, len(ct))
	t0 = time.Now()
	for i := 0; i < cryptIters; i++ {
		copy(ctCopy, ct)
		_, err = crypt.DecryptAEADInPlace(ctCopy, aead)
		if err != nil {
			t.Fatal(err)
		}
	}
	decCryptMBs := (float64(cryptIters*DefaultChunkSize) / (1024 * 1024)) / time.Since(t0).Seconds()
	t.Logf("AES-256-GCM 32KiB: enc=%.1f MB/s, dec=%.1f MB/s", encCryptMBs, decCryptMBs)

	codecs := []CodecID{CodecRaw, CodecS2, CodecZstdFast, CodecZstdDefault, CodecZstdBetter, CodecZstdBest, CodecHuffman}
	var encBuf, decBuf []byte
	for _, sf := range sampleFiles {
		raw, err := os.ReadFile(filepath.Join(dataDir, sf.file))
		if err != nil {
			t.Logf("skip %s: %v", sf.name, err)
			continue
		}
		if len(raw) > 512<<10 {
			raw = raw[:512<<10]
		}
		var chunks [][]byte
		for off := 0; off < len(raw); off += DefaultChunkSize {
			end := off + DefaultChunkSize
			if end > len(raw) {
				end = len(raw)
			}
			chunks = append(chunks, raw[off:end])
		}
		t.Logf("--- Dataset: %s (%d chunks) ---", sf.name, len(chunks))
		for _, cid := range codecs {
			// Warmup
			for _, ch := range chunks {
				encBuf, _ = EncodeTo(encBuf[:0], ch, cid)
			}
			tStart := time.Now()
			totalIn, totalOut := 0, 0
			encoded := make([][]byte, len(chunks))
			const reps = 8
			for r := 0; r < reps; r++ {
				for idx, ch := range chunks {
					encBuf, err = EncodeTo(encBuf[:0], ch, cid)
					if err != nil {
						t.Fatal(err)
					}
					if r == 0 {
						encoded[idx] = append([]byte(nil), encBuf...)
						totalIn += len(ch)
						totalOut += len(encBuf)
					}
				}
			}
			encMBs := (float64(totalIn*reps) / (1024 * 1024)) / time.Since(tStart).Seconds()

			tDec := time.Now()
			for r := 0; r < reps; r++ {
				for _, ech := range encoded {
					decBuf, err = DecodeTo(decBuf[:0], ech, cid, DefaultChunkSize)
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			decMBs := (float64(totalIn*reps) / (1024 * 1024)) / time.Since(tDec).Seconds()
			t.Logf("  %-12s ratio=%.3f  v_enc=%7.1f MB/s  v_dec=%7.1f MB/s",
				cid.String(), float64(totalOut)/float64(totalIn), encMBs, decMBs)
		}
	}
}

func BenchmarkCodecEncodeHotPath(b *testing.B) {
	src := bytes.Repeat([]byte(`{"ts":1796380001,"level":"INFO","ip":"10.0.1.42","method":"POST","path":"/api/v1/chunk","status":200}`+"\n"), 400)[:DefaultChunkSize]
	codecs := []CodecID{CodecRaw, CodecS2, CodecZstdFast, CodecZstdDefault, CodecZstdBetter}
	for _, cid := range codecs {
		b.Run(fmt.Sprintf("Encode_%s", cid.String()), func(b *testing.B) {
			dst := make([]byte, 0, DefaultChunkSize+4096)
			// Warmup pool
			dst, _ = EncodeTo(dst[:0], src, cid)
			b.ReportAllocs()
			b.SetBytes(int64(len(src)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var err error
				dst, err = EncodeTo(dst[:0], src, cid)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
