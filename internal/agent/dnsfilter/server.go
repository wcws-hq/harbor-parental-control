package dnsfilter

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/miekg/dns"

	"harbor/internal/agent/platform"
	"harbor/internal/agent/safego"
)

// shutdownWait bounds how long closing the sockets may take.
const shutdownWait = 2 * time.Second

// Server owns the loopback sockets: UDP and TCP on each address.
type Server struct {
	handler dns.Handler
	udp     []net.PacketConn
	tcp     []net.Listener
}

// Listen binds UDP and TCP on every address. The first address is required; a
// later one that cannot be bound (IPv6 may be switched off) is skipped.
func Listen(addrs []string, h dns.Handler) (*Server, error) {
	s := &Server{handler: h}
	for i, a := range addrs {
		udp, tcp, err := bind(a)
		if err != nil {
			if i == 0 {
				s.close()
				return nil, err
			}
			slog.Debug("DNS filter skips an address", "addr", a, "err", err)
			continue
		}
		s.udp = append(s.udp, udp)
		s.tcp = append(s.tcp, tcp)
	}
	if len(s.udp) == 0 {
		return nil, fmt.Errorf("no address to listen on")
	}
	return s, nil
}

// bind opens a TCP listener and a UDP socket on the same address. With port 0
// both get the same free port, which is what tests use. On Windows the sockets
// are exclusive, so no other program can bind the port next to the filter.
func bind(addr string) (net.PacketConn, net.Listener, error) {
	_, port, _ := net.SplitHostPort(addr)
	lc := platform.ListenConfig()
	for try := 0; ; try++ {
		tcp, err := lc.Listen(context.Background(), "tcp", addr)
		if err != nil {
			return nil, nil, err
		}
		udp, err := lc.ListenPacket(context.Background(), "udp", tcp.Addr().String())
		if err == nil {
			return udp, tcp, nil
		}
		tcp.Close()
		if port != "0" || try >= 5 {
			return nil, nil, err
		}
	}
}

// Addr is the first address that was bound, as host:port.
func (s *Server) Addr() string { return s.udp[0].LocalAddr().String() }

func (s *Server) close() {
	for _, c := range s.udp {
		c.Close()
	}
	for _, l := range s.tcp {
		l.Close()
	}
}

// Serve answers queries until ctx ends or a socket fails, then closes every
// socket. It returns nil after ctx ended and the failure otherwise.
func (s *Server) Serve(ctx context.Context) error {
	var servers []*dns.Server
	for i := range s.udp {
		servers = append(servers,
			&dns.Server{PacketConn: s.udp[i], Handler: s.handler, UDPSize: ednsSize},
			&dns.Server{Listener: s.tcp[i], Handler: s.handler},
		)
	}
	started := make(chan struct{}, len(servers))
	failed := make(chan error, len(servers))
	var g safego.Group
	for _, srv := range servers {
		srv.NotifyStartedFunc = func() { started <- struct{}{} }
		g.Go("dns-serve", func() {
			if err := srv.ActivateAndServe(); err != nil {
				failed <- err
			}
		})
	}

	// A server cannot be shut down before it has started, so wait for all of
	// them (or the first failure).
	var err error
	for n := 0; n < len(servers) && err == nil; {
		select {
		case <-started:
			n++
		case err = <-failed:
		}
	}
	if err == nil {
		select {
		case <-ctx.Done():
		case err = <-failed:
		}
	}

	sctx, cancel := context.WithTimeout(context.Background(), shutdownWait)
	defer cancel()
	for _, srv := range servers {
		srv.ShutdownContext(sctx)
	}
	s.close()
	g.Wait()
	return err
}
