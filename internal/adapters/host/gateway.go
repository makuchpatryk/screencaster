package host

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// dockerHostName is the name Docker Desktop gives the machine that runs the
// containers; on Linux with the plain bridge it does not resolve.
const dockerHostName = "host.docker.internal"

// lookupTimeout bounds the one name lookup done at startup.
const lookupTimeout = time.Second

// ErrNoGateway means the route table has no usable default route.
var ErrNoGateway = errors.New("no default route")

// DefaultGateway reads a /proc/net/route table and returns the gateway of its
// default route (destination and mask 00000000). The gateway is a hex u32 in
// host order, so on a little-endian machine 010011AC is 172.17.0.1.
func DefaultGateway(r io.Reader) (netip.Addr, error) {
	sc := bufio.NewScanner(r)
	sc.Scan() // header: Iface Destination Gateway Flags RefCnt Use Metric Mask ...
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		v, err := strconv.ParseUint(f[2], 16, 32)
		if err != nil {
			return netip.Addr{}, fmt.Errorf("route table: bad gateway %q: %w", f[2], err)
		}
		gw := netip.AddrFrom4([4]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)})
		if gw.IsUnspecified() {
			continue // an on-link default has no gateway to name
		}
		return gw, nil
	}
	if err := sc.Err(); err != nil {
		return netip.Addr{}, fmt.Errorf("route table: %w", err)
	}
	return netip.Addr{}, ErrNoGateway
}

// Env is what HostAddress asks of the machine, so tests supply their own.
type Env struct {
	// Exists reports whether a file exists (the container markers).
	Exists func(path string) bool
	// Lookup resolves a name to addresses.
	Lookup func(ctx context.Context, name string) ([]string, error)
	// Route opens the kernel route table.
	Route func() (io.ReadCloser, error)
}

// OSEnv is the real machine.
func OSEnv() Env {
	return Env{
		Exists: func(path string) bool { _, err := os.Stat(path); return err == nil },
		Lookup: net.DefaultResolver.LookupHost,
		Route:  func() (io.ReadCloser, error) { return os.Open("/proc/net/route") },
	}
}

// HostAddress is the address the app's browser reaches the developer's machine
// by, found once at startup (decision 94): outside a container `localhost`;
// inside one, `host.docker.internal` when that name resolves (Docker
// Desktop), else the default gateway (a Linux bridge, e.g. 172.17.0.1). It is
// "" when nothing is found; the caller says so on stderr.
func HostAddress(ctx context.Context, e Env) string {
	if !e.Exists("/.dockerenv") && !e.Exists("/run/.containerenv") {
		return "localhost"
	}
	lctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	if addrs, err := e.Lookup(lctx, dockerHostName); err == nil && len(addrs) > 0 {
		return dockerHostName
	}
	rc, err := e.Route()
	if err != nil {
		return ""
	}
	defer func() { _ = rc.Close() }()
	gw, err := DefaultGateway(rc)
	if err != nil {
		return ""
	}
	return gw.String()
}
