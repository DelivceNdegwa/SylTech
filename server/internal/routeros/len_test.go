package routeros

import (
	"bufio"
	"bytes"
	"testing"
)

func TestLengthEncodingRoundTrips(t *testing.T) {
	for _, n := range []int{0, 1, 0x7F, 0x80, 0x3FFF, 0x4000, 0x1FFFFF, 0x200000, 0xFFFFFFF, 0x10000000} {
		got, err := readLen(bufio.NewReader(bytes.NewReader(appendLen(nil, n))))
		if err != nil || got != n {
			t.Errorf("length %#x came back as %#x (%v)", n, got, err)
		}
	}
}
