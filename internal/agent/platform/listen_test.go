package platform

import (
	"context"
	"testing"
)

func TestListenConfigRefusesASecondListenerOnTheSameAddress(t *testing.T) {
	lc := ListenConfig()
	first, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	// no other program may share the port the service holds
	if second, err := lc.Listen(context.Background(), "tcp", first.Addr().String()); err == nil {
		second.Close()
		t.Fatal("a second listener bound the same address")
	}
	if udp, err := lc.ListenPacket(context.Background(), "udp", "127.0.0.1:0"); err != nil {
		t.Fatalf("UDP: %v", err)
	} else {
		udp.Close()
	}
}
