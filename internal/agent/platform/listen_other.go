//go:build !windows

package platform

import "net"

// ListenConfig returns the configuration every Harbor loopback listener uses.
//
// Go sets SO_REUSEADDR on Unix listeners. On macOS that option only lets a
// socket bound to a specific address coexist with a wildcard socket on the
// same port, and the specific address wins: the service binds 127.0.0.1, so a
// program that later binds 0.0.0.0 on the same port receives nothing from
// loopback. Two sockets on the very same address need SO_REUSEPORT as well,
// which Go never sets. Nothing more is needed here.
func ListenConfig() net.ListenConfig { return net.ListenConfig{} }
