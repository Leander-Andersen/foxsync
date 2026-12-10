package platform

import (
	"encoding/binary"
	"reflect"
	"testing"
)

func row(addr [4]byte, port int, pid int) []byte {
	b := make([]byte, 24)
	binary.LittleEndian.PutUint32(b[0:], 2) // MIB_TCP_STATE_LISTEN
	copy(b[4:], addr[:])
	b[8], b[9] = byte(port>>8), byte(port&0xFF) // network byte order
	binary.LittleEndian.PutUint32(b[20:], uint32(pid))
	return b
}

func table(rows ...[]byte) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, uint32(len(rows)))
	for _, r := range rows {
		b = append(b, r...)
	}
	return b
}

func TestParseTCPListenerTable(t *testing.T) {
	loop, any, other := [4]byte{127, 0, 0, 1}, [4]byte{0, 0, 0, 0}, [4]byte{192, 0, 2, 7}
	tab := table(
		row(loop, 43817, 1111),  // the GUI server
		row(loop, 8080, 2222),   // another port
		row(other, 43817, 3333), // same port but a LAN address only: not reachable as 127.0.0.1
		row(any, 43817, 4444),   // every address: a different program that also answers on 127.0.0.1
	)
	if got := ParseTCPListenerTable(tab, 43817); !reflect.DeepEqual(got, []int{1111, 4444}) {
		t.Fatalf("got %v", got)
	}
	if got := ParseTCPListenerTable(tab, 9); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	// short or lying buffers must not panic
	if got := ParseTCPListenerTable(nil, 1); got != nil {
		t.Fatal(got)
	}
	trunc := table(row(loop, 43817, 1))
	if got := ParseTCPListenerTable(trunc[:20], 43817); len(got) != 0 {
		t.Fatalf("truncated row: %v", got)
	}
	big := table(row(loop, 43817, 1))
	binary.LittleEndian.PutUint32(big, 5000)
	if got := ParseTCPListenerTable(big, 43817); !reflect.DeepEqual(got, []int{1}) {
		t.Fatalf("count larger than the buffer: %v", got)
	}
}
