package platform

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func tcpRow(local, remote netip.AddrPort, pid uint32) []byte {
	b := make([]byte, tcpRowSize)
	binary.LittleEndian.PutUint32(b[0:], 5) // state: established
	l, r := local.Addr().As4(), remote.Addr().As4()
	copy(b[4:], l[:])
	binary.BigEndian.PutUint16(b[8:], local.Port())
	copy(b[12:], r[:])
	binary.BigEndian.PutUint16(b[16:], remote.Port())
	binary.LittleEndian.PutUint32(b[20:], pid)
	return b
}

func tcpTable(rows ...[]byte) []byte {
	b := binary.LittleEndian.AppendUint32(nil, uint32(len(rows)))
	for _, r := range rows {
		b = append(b, r...)
	}
	return b
}

func TestTCPOwnerTable(t *testing.T) {
	svc := netip.MustParseAddrPort("127.0.0.1:47831")
	cli := netip.MustParseAddrPort("127.0.0.1:50123")
	other := netip.MustParseAddrPort("127.0.0.1:50124")
	buf := tcpTable(
		tcpRow(svc, cli, 4),    // the service's end
		tcpRow(cli, svc, 4321), // the client's end
		tcpRow(other, svc, 999),
	)
	rows, err := parseTCPOwnerTable(buf)
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows = %v, %v", rows, err)
	}
	if pid, ok := clientPID(rows, cli, svc); !ok || pid != 4321 {
		t.Errorf("pid = %d, %v; want the client's end, not the service's", pid, ok)
	}
	if pid, ok := clientPID(rows, other, svc); !ok || pid != 999 {
		t.Errorf("pid = %d, %v", pid, ok)
	}
	if _, ok := clientPID(rows, netip.MustParseAddrPort("127.0.0.1:1"), svc); ok {
		t.Error("an unknown connection matched")
	}
}

func TestTCPOwnerTableRejectsShortBuffers(t *testing.T) {
	if _, err := parseTCPOwnerTable(nil); err == nil {
		t.Error("empty buffer accepted")
	}
	b := tcpTable(tcpRow(netip.MustParseAddrPort("127.0.0.1:1"), netip.MustParseAddrPort("127.0.0.1:2"), 1))
	if _, err := parseTCPOwnerTable(b[:len(b)-1]); err == nil {
		t.Error("truncated row accepted")
	}
	huge := binary.LittleEndian.AppendUint32(nil, 1<<31)
	if _, err := parseTCPOwnerTable(huge); err == nil {
		t.Error("row count larger than the buffer accepted")
	}
}
