package fsaccess

import "math"

// integer is the types that the fields of statfs have, which differ between
// systems and architectures.
type integer interface {
	~int32 | ~int64 | ~uint32 | ~uint64
}

// bytesOf is blocks of size bytes each, kept within int64. A negative count,
// as where the reserved space is used, is 0.
func bytesOf[B, S integer](blocks B, size S) int64 {
	if blocks <= 0 || size <= 0 {
		return 0
	}
	b, s := uint64(blocks), uint64(size)
	if b > math.MaxInt64/s {
		return math.MaxInt64
	}
	return int64(b * s)
}
