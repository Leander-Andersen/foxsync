package platform

import "encoding/binary"

// ParseTCPListenerTable reads the buffer GetExtendedTcpTable returns for TCP_TABLE_OWNER_PID_LISTENER (IPv4): a
// uint32 entry count followed by MIB_TCPROW_OWNER_PID rows {State, LocalAddr, LocalPort, RemoteAddr, RemotePort,
// OwningPid}, six uint32 each. It returns the pids of the listeners on port that accept connections from 127.0.0.1
// (bound to 127.0.0.1 or to every address). The local port is in network byte order in the low 16 bits. OS-neutral so
// it is tested on Linux.
func ParseTCPListenerTable(b []byte, port int) []int {
	if len(b) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b))
	var pids []int
	for i := 0; i < n; i++ {
		off := 4 + i*24
		if off+24 > len(b) {
			break
		}
		addr := binary.LittleEndian.Uint32(b[off+4:])           // network order bytes read as little-endian
		lport := binary.LittleEndian.Uint32(b[off+8:]) & 0xFFFF // network order in the low 16 bits
		p := int(lport>>8 | (lport&0xFF)<<8)
		if p != port {
			continue
		}
		// 127.0.0.1 is the bytes 7F 00 00 01, which read little-endian is 0x0100007F; 0.0.0.0 listens everywhere
		if addr != 0x0100007F && addr != 0 {
			continue
		}
		pids = append(pids, int(binary.LittleEndian.Uint32(b[off+20:])))
	}
	return pids
}
