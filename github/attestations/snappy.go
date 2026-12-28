package attestations

import (
	"encoding/binary"
	"errors"
)

var (
	errSnappy   = errors.New("not a whole Snappy block")
	errTooLarge = errors.New("the Snappy block passes the bound")
)

// unsnappy is the content of src, one Snappy block, of at most limit bytes
// (https://github.com/google/snappy/blob/main/format_description.txt).
func unsnappy(src []byte, limit int) ([]byte, error) {
	size, used := binary.Uvarint(src)
	switch {
	case used <= 0:
		return nil, errSnappy
	case size > uint64(max(limit, 0)):
		return nil, errTooLarge
	}
	src = src[used:]
	out := make([]byte, 0, size)
	for len(src) > 0 {
		length, back, rest, ok := element(src)
		if !ok || length > size-uint64(len(out)) || back > uint64(len(out)) {
			return nil, errSnappy
		}
		src = rest
		if back == 0 {
			if length > uint64(len(src)) {
				return nil, errSnappy
			}
			out, src = append(out, src[:length]...), src[length:]
			continue
		}
		// A copy may reach into what it writes, so it goes byte by byte.
		for range length {
			out = append(out, out[uint64(len(out))-back])
		}
	}
	if uint64(len(out)) != size {
		return nil, errSnappy
	}
	return out, nil
}

// element is the element src starts with: length bytes, copied from back
// bytes before the end of the content so far, or for a back of 0 those rest
// starts with. ok is false for an element cut short or a copy from 0 back.
func element(src []byte) (length, back uint64, rest []byte, ok bool) {
	tag, literal := src[0], src[0]&3 == 0
	length = uint64(tag>>2) + 1
	width := [...]int{0, 1, 2, 4}[tag&3]
	if literal && length > 60 {
		width = int(tag>>2) - 59
	}
	if len(src) < 1+width {
		return 0, 0, nil, false
	}
	var number uint64
	for i, b := range src[1 : 1+width] {
		number |= uint64(b) << (8 * i)
	}
	rest = src[1+width:]
	switch {
	case literal && width > 0:
		return number + 1, 0, rest, true
	case literal:
		return length, 0, rest, true
	case width == 1:
		length, number = uint64(tag>>2&7)+4, number|uint64(tag>>5)<<8
	}
	return length, number, rest, number > 0
}
