package adapt

import (
	"errors"
	"fmt"
)

// TransformID identifies reversible domain transforms from Phase 4 (II-lite,
// inspired by GPX arXiv:2610.02236v2).
type TransformID uint8

const (
	XformIdentity  TransformID = 0
	XformStride2   TransformID = 1
	XformColumnar  TransformID = 2 // Param = stride p in [2..64]
	XformBF16Ortho TransformID = 3
	XformBCJX86    TransformID = 4 // stretch

	NumXforms = 4 // 0..3 implemented in II-lite core
)

var ErrUnknownTransform = errors.New("adapt: unknown transform ID")

func (x TransformID) String() string {
	switch x {
	case XformIdentity:
		return "identity"
	case XformStride2:
		return "stride2"
	case XformColumnar:
		return "columnar"
	case XformBF16Ortho:
		return "bf16_ortho"
	case XformBCJX86:
		return "bcj_x86"
	default:
		return fmt.Sprintf("xform(%d)", uint8(x))
	}
}

// TransformSpec fully defines a reversible transform and its parameter.
type TransformSpec struct {
	ID    TransformID
	Param uint8 // e.g., column period p for XformColumnar
}

// ApplyTransform applies the forward bijective transform of src into dst.
// fileOffset is the chunk's byte offset in the file (used for phase alignment
// of XformColumnar when p does not divide DefaultChunkSize, per agent.md §3.2).
// Pure Go, scalar, 0 heap allocs when cap(dst) >= len(src).
func ApplyTransform(dst, src []byte, spec TransformSpec, fileOffset int64) ([]byte, error) {
	n := len(src)
	if cap(dst) < n {
		dst = make([]byte, n)
	} else {
		dst = dst[:n]
	}
	if n == 0 || spec.ID == XformIdentity {
		copy(dst, src)
		return dst, nil
	}

	switch spec.ID {
	case XformStride2:
		// Even bytes first, odd bytes second (exact bijection for any n, even or odd).
		half := (n + 1) / 2
		evenDst := dst[:half]
		oddDst := dst[half:]
		j := 0
		i := 0
		for ; i+1 < n; i += 2 {
			evenDst[j] = src[i]
			oddDst[j] = src[i+1]
			j++
		}
		if i < n {
			evenDst[j] = src[i]
		}
		return dst, nil

	case XformColumnar:
		p := int(spec.Param)
		if p < 2 || p > 64 {
			return nil, fmt.Errorf("adapt: invalid columnar period %d", p)
		}
		// Per agent.md §3.2: phase = (p - (offset % p)) % p
		// Layout: [head phase bytes][transposed full records][tail remainder bytes]
		phase := int((int64(p) - (fileOffset % int64(p))) % int64(p))
		if phase >= n {
			copy(dst, src)
			return dst, nil
		}
		copy(dst[:phase], src[:phase])
		rem := n - phase
		rows := rem / p
		tail := rem % p
		if rows <= 1 {
			copy(dst[phase:], src[phase:])
			return dst, nil
		}
		bodySrc := src[phase : phase+rows*p]
		bodyDst := dst[phase : phase+rows*p]
		// Transpose rows x p -> p x rows
		for r := 0; r < rows; r++ {
			rowBase := r * p
			for c := 0; c < p; c++ {
				bodyDst[c*rows+r] = bodySrc[rowBase+c]
			}
		}
		if tail > 0 {
			copy(dst[phase+rows*p:], src[phase+rows*p:])
		}
		return dst, nil

	case XformBF16Ortho:
		// Exact 16-bit bijection from agent.md Phase 4.3:
		// For little-endian 16-bit word w = uint16(src[2i]) | uint16(src[2i+1])<<8:
		//   E  = byte((w >> 7) & 0xFF)                // 8-bit exponent grouped together
		//   SM = byte(((w >> 15) << 7) | (w & 0x7F))  // sign (bit 7) + 7-bit mantissa
		// Layout: [all E bytes][all SM bytes][optional trailing odd byte]
		pairs := n / 2
		eDst := dst[:pairs]
		smDst := dst[pairs : 2*pairs]
		for i := 0; i < pairs; i++ {
			lo := src[2*i]
			hi := src[2*i+1]
			// w = (hi << 8) | lo
			// E = ((hi & 0x7F) << 1) | (lo >> 7)
			// SM = (hi & 0x80) | (lo & 0x7F)
			eDst[i] = ((hi & 0x7F) << 1) | (lo >> 7)
			smDst[i] = (hi & 0x80) | (lo & 0x7F)
		}
		if n&1 == 1 {
			dst[n-1] = src[n-1]
		}
		return dst, nil

	default:
		return nil, fmt.Errorf("%w: %d", ErrUnknownTransform, uint8(spec.ID))
	}
}

// InverseTransform reverses ApplyTransform bit-for-bit.
func InverseTransform(dst, src []byte, spec TransformSpec, fileOffset int64) ([]byte, error) {
	n := len(src)
	if cap(dst) < n {
		dst = make([]byte, n)
	} else {
		dst = dst[:n]
	}
	if n == 0 || spec.ID == XformIdentity {
		copy(dst, src)
		return dst, nil
	}

	switch spec.ID {
	case XformStride2:
		half := (n + 1) / 2
		evenSrc := src[:half]
		oddSrc := src[half:]
		j := 0
		i := 0
		for ; i+1 < n; i += 2 {
			dst[i] = evenSrc[j]
			dst[i+1] = oddSrc[j]
			j++
		}
		if i < n {
			dst[i] = evenSrc[j]
		}
		return dst, nil

	case XformColumnar:
		p := int(spec.Param)
		if p < 2 || p > 64 {
			return nil, fmt.Errorf("adapt: invalid columnar period %d", p)
		}
		phase := int((int64(p) - (fileOffset % int64(p))) % int64(p))
		if phase >= n {
			copy(dst, src)
			return dst, nil
		}
		copy(dst[:phase], src[:phase])
		rem := n - phase
		rows := rem / p
		tail := rem % p
		if rows <= 1 {
			copy(dst[phase:], src[phase:])
			return dst, nil
		}
		bodySrc := src[phase : phase+rows*p]
		bodyDst := dst[phase : phase+rows*p]
		for c := 0; c < p; c++ {
			colBase := c * rows
			for r := 0; r < rows; r++ {
				bodyDst[r*p+c] = bodySrc[colBase+r]
			}
		}
		if tail > 0 {
			copy(dst[phase+rows*p:], src[phase+rows*p:])
		}
		return dst, nil

	case XformBF16Ortho:
		pairs := n / 2
		eSrc := src[:pairs]
		smSrc := src[pairs : 2*pairs]
		for i := 0; i < pairs; i++ {
			e := eSrc[i]
			sm := smSrc[i]
			// hi = (sm & 0x80) | (e >> 1)
			// lo = ((e & 0x01) << 7) | (sm & 0x7F)
			dst[2*i] = ((e & 0x01) << 7) | (sm & 0x7F)
			dst[2*i+1] = (sm & 0x80) | (e >> 1)
		}
		if n&1 == 1 {
			dst[n-1] = src[n-1]
		}
		return dst, nil

	default:
		return nil, fmt.Errorf("%w: %d", ErrUnknownTransform, uint8(spec.ID))
	}
}
