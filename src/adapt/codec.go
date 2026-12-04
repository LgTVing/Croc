package adapt

import (
	"errors"
	"fmt"
	"sync"

	"github.com/klauspost/compress/s2"
	"github.com/klauspost/compress/zstd"
	"github.com/schollz/croc/v11/src/compress"
)

// CodecID identifies the per-chunk compression codec stored in the low 7 bits
// of the chunk header byte. Bit 7 (CodecTransformFlag) indicates a 2-byte
// [TransformID][Param] prefix follows the CodecID byte (Phase 4, II-lite).
type CodecID uint8

const (
	CodecRaw         CodecID = 0x00
	CodecS2          CodecID = 0x01
	CodecZstdFast    CodecID = 0x02 // zstd.SpeedFastest
	CodecZstdDefault CodecID = 0x03 // zstd.SpeedDefault
	CodecZstdBetter  CodecID = 0x04 // zstd.SpeedBetterCompression (~level 7 in klauspost)
	CodecZstdBest    CodecID = 0x05 // zstd.SpeedBestCompression (slow links < ~10 Mbps)
	CodecHuffman     CodecID = 0x06 // legacy Huffman (v1 / reference only, not chosen by v2)

	NumCodecs        = 7
	NumV2Codecs      = 6 // 0x00..0x05 selectable by v2
	CodecTransformBit CodecID = 0x80
	CodecMask         CodecID = 0x7F
)

// DefaultChunkSize matches croc's models.TCP_BUFFER_SIZE / 2 (32 KiB).
const DefaultChunkSize = 32 * 1024

var (
	ErrUnknownCodec       = errors.New("adapt: unknown codec ID")
	ErrDecompressedTooBig = errors.New("adapt: decompressed chunk exceeds maximum size")
)

func (c CodecID) String() string {
	switch c & CodecMask {
	case CodecRaw:
		return "raw"
	case CodecS2:
		return "s2"
	case CodecZstdFast:
		return "zstd-fast"
	case CodecZstdDefault:
		return "zstd-default"
	case CodecZstdBetter:
		return "zstd-better"
	case CodecZstdBest:
		return "zstd-best"
	case CodecHuffman:
		return "huffman"
	default:
		return fmt.Sprintf("unknown(0x%02x)", uint8(c))
	}
}

// ParseCodec parses a codec name for CROC_ADAPT_FORCE.
func ParseCodec(s string) (CodecID, bool) {
	switch s {
	case "raw", "none":
		return CodecRaw, true
	case "s2":
		return CodecS2, true
	case "zstd-fast", "zstd1", "zstd-1":
		return CodecZstdFast, true
	case "zstd-default", "zstd", "zstd3", "zstd-3":
		return CodecZstdDefault, true
	case "zstd-better", "zstd6", "zstd7", "zstd-7":
		return CodecZstdBetter, true
	case "zstd-best", "zstd9":
		return CodecZstdBest, true
	case "huffman":
		return CodecHuffman, true
	default:
		return CodecRaw, false
	}
}

func makeZstdEncoderPool(level zstd.EncoderLevel) *sync.Pool {
	return &sync.Pool{
		New: func() any {
			enc, err := zstd.NewWriter(nil,
				zstd.WithEncoderLevel(level),
				zstd.WithEncoderCRC(false),
				zstd.WithEncoderConcurrency(1),
				zstd.WithWindowSize(DefaultChunkSize),
				zstd.WithLowerEncoderMem(true),
			)
			if err != nil {
				panic(err)
			}
			return enc
		},
	}
}

var (
	zstdFastPool    = makeZstdEncoderPool(zstd.SpeedFastest)
	zstdDefaultPool = makeZstdEncoderPool(zstd.SpeedDefault)
	zstdBetterPool  = makeZstdEncoderPool(zstd.SpeedBetterCompression)
	zstdBestPool    = makeZstdEncoderPool(zstd.SpeedBestCompression)

	zstdDecPool = &sync.Pool{
		New: func() any {
			dec, err := zstd.NewReader(nil,
				zstd.WithDecoderConcurrency(1),
				zstd.WithDecoderMaxWindow(64<<10),
				zstd.WithDecoderMaxMemory(1<<20),
			)
			if err != nil {
				panic(err)
			}
			return dec
		},
	}
)

// EncodeTo compresses src using codec id, reusing dst's backing array to avoid
// heap allocations on the hot path.
func EncodeTo(dst, src []byte, id CodecID) ([]byte, error) {
	switch id & CodecMask {
	case CodecRaw:
		if cap(dst) < len(src) {
			dst = make([]byte, len(src))
		} else {
			dst = dst[:len(src)]
		}
		copy(dst, src)
		return dst, nil

	case CodecS2:
		maxLen := s2.MaxEncodedLen(len(src))
		if maxLen < 0 {
			return nil, errors.New("adapt: s2 input too large")
		}
		if cap(dst) < maxLen {
			dst = make([]byte, maxLen)
		} else {
			dst = dst[:maxLen]
		}
		return s2.Encode(dst, src), nil

	case CodecZstdFast:
		return encodeZstdPool(zstdFastPool, dst, src), nil

	case CodecZstdDefault:
		return encodeZstdPool(zstdDefaultPool, dst, src), nil

	case CodecZstdBetter:
		return encodeZstdPool(zstdBetterPool, dst, src), nil

	case CodecZstdBest:
		return encodeZstdPool(zstdBestPool, dst, src), nil

	case CodecHuffman:
		return compress.CompressTo(dst, src), nil

	default:
		return nil, fmt.Errorf("%w: 0x%02x", ErrUnknownCodec, uint8(id))
	}
}

func encodeZstdPool(pool *sync.Pool, dst, src []byte) []byte {
	enc := pool.Get().(*zstd.Encoder)
	out := enc.EncodeAll(src, dst[:0])
	pool.Put(enc)
	return out
}

// DecodeTo decompresses src using codec id into dst, strictly bounding the
// decoded output size by maxSize.
func DecodeTo(dst, src []byte, id CodecID, maxSize int) ([]byte, error) {
	if maxSize < 0 {
		return nil, fmt.Errorf("adapt: invalid maxSize %d", maxSize)
	}
	switch id & CodecMask {
	case CodecRaw:
		if len(src) > maxSize {
			return nil, ErrDecompressedTooBig
		}
		if cap(dst) < len(src) {
			dst = make([]byte, len(src))
		} else {
			dst = dst[:len(src)]
		}
		copy(dst, src)
		return dst, nil

	case CodecS2:
		decLen, err := s2.DecodedLen(src)
		if err != nil {
			return nil, fmt.Errorf("adapt: s2 decoded len: %w", err)
		}
		if decLen > maxSize {
			return nil, ErrDecompressedTooBig
		}
		if cap(dst) < decLen {
			dst = make([]byte, decLen)
		} else {
			dst = dst[:decLen]
		}
		out, err := s2.Decode(dst, src)
		if err != nil {
			return nil, fmt.Errorf("adapt: s2 decode: %w", err)
		}
		if len(out) > maxSize {
			return nil, ErrDecompressedTooBig
		}
		return out, nil

	case CodecZstdFast, CodecZstdDefault, CodecZstdBetter, CodecZstdBest:
		dec := zstdDecPool.Get().(*zstd.Decoder)
		out, err := dec.DecodeAll(src, dst[:0])
		zstdDecPool.Put(dec)
		if err != nil {
			return nil, fmt.Errorf("adapt: zstd decode: %w", err)
		}
		if len(out) > maxSize {
			return nil, ErrDecompressedTooBig
		}
		return out, nil

	case CodecHuffman:
		out, err := compress.DecompressTo(dst, src, int64(maxSize))
		if err != nil {
			if errors.Is(err, compress.ErrDecompressedSizeExceeded) {
				return nil, ErrDecompressedTooBig
			}
			return nil, fmt.Errorf("adapt: huffman decode: %w", err)
		}
		return out, nil

	default:
		return nil, fmt.Errorf("%w: 0x%02x", ErrUnknownCodec, uint8(id))
	}
}
