package platform

import (
	"encoding/binary"
	"errors"
	"net/netip"
)

// tcpOwner is one row of the Windows IPv4 TCP table with owning process ids
// (MIB_TCPROW_OWNER_PID). The parser is free of any OS call so it is tested on
// every platform.
type tcpOwner struct {
	local, remote netip.AddrPort
	pid           uint32
}

const tcpRowSize = 24 // six DWORDs: state, local addr, local port, remote addr, remote port, pid

// parseTCPOwnerTable reads the buffer GetExtendedTcpTable fills for
// TCP_TABLE_OWNER_PID_ALL: a row count followed by that many rows. Addresses
// and ports are in network byte order; a port occupies the low 16 bits of its
// DWORD.
func parseTCPOwnerTable(buf []byte) ([]tcpOwner, error) {
	if len(buf) < 4 {
		return nil, errors.New("TCP table is too short")
	}
	n := int(binary.LittleEndian.Uint32(buf))
	rows := buf[4:]
	if n < 0 || n > len(rows)/tcpRowSize {
		return nil, errors.New("TCP table is shorter than its row count")
	}
	out := make([]tcpOwner, 0, n)
	for i := range n {
		r := rows[i*tcpRowSize:]
		out = append(out, tcpOwner{
			local:  netip.AddrPortFrom(netip.AddrFrom4([4]byte(r[4:8])), binary.BigEndian.Uint16(r[8:10])),
			remote: netip.AddrPortFrom(netip.AddrFrom4([4]byte(r[12:16])), binary.BigEndian.Uint16(r[16:18])),
			pid:    binary.LittleEndian.Uint32(r[20:24]),
		})
	}
	return out, nil
}

// clientPID finds the process that owns the client end of the connection
// remote -> local: the row whose local end is remote and whose remote end is
// local.
func clientPID(rows []tcpOwner, remote, local netip.AddrPort) (uint32, bool) {
	for _, r := range rows {
		if r.local == remote && r.remote == local {
			return r.pid, true
		}
	}
	return 0, false
}
