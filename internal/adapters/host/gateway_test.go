package host

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

const routeHeader = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"

func TestDefaultGateway(t *testing.T) {
	tests := []struct {
		name  string
		table string
		want  string
		fail  bool
	}{
		{"bridge default row", routeHeader +
			"eth0\t00000000\t010011AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n" +
			"eth0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n", "172.17.0.1", false},
		{"non-default row first", routeHeader +
			"eth0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n" +
			"eth0\t00000000\t0102A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n", "192.168.2.1", false},
		{"destination zero but a real mask is no default", routeHeader +
			"eth0\t00000000\t010011AC\t0003\t0\t0\t0\t0000FFFF\t0\t0\t0\n", "", true},
		{"no default row", routeHeader +
			"eth0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n", "", true},
		{"on-link default has no gateway", routeHeader +
			"eth0\t00000000\t00000000\t0001\t0\t0\t0\t00000000\t0\t0\t0\n", "", true},
		{"bad hex", routeHeader +
			"eth0\t00000000\tZZZZ11AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n", "", true},
		{"header only", routeHeader, "", true},
		{"empty", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw, err := DefaultGateway(strings.NewReader(tt.table))
			if tt.fail {
				if err == nil {
					t.Fatalf("DefaultGateway() = %s, want an error", gw)
				}
				return
			}
			if err != nil || gw.String() != tt.want {
				t.Errorf("DefaultGateway() = %v, %v, want %s", gw, err, tt.want)
			}
		})
	}
}

func TestDefaultGateway_noRouteIsErrNoGateway(t *testing.T) {
	_, err := DefaultGateway(strings.NewReader(routeHeader))
	if !errors.Is(err, ErrNoGateway) {
		t.Errorf("error = %v, want ErrNoGateway", err)
	}
}

func TestHostAddress(t *testing.T) {
	bridge := routeHeader + "eth0\t00000000\t010011AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"
	tests := []struct {
		name    string
		files   []string // existing marker files
		resolve bool     // host.docker.internal resolves
		route   string   // "": the table cannot be opened
		want    string
	}{
		{"not in a container", nil, false, bridge, "localhost"},
		{"docker marker, name resolves", []string{"/.dockerenv"}, true, bridge, "host.docker.internal"},
		{"podman marker, name resolves", []string{"/run/.containerenv"}, true, bridge, "host.docker.internal"},
		{"docker marker, bridge gateway", []string{"/.dockerenv"}, false, bridge, "172.17.0.1"},
		{"container, no name, no route table", []string{"/.dockerenv"}, false, "", ""},
		{"container, no name, no default row", []string{"/.dockerenv"}, false, routeHeader, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := Env{
				Exists: func(p string) bool {
					for _, f := range tt.files {
						if f == p {
							return true
						}
					}
					return false
				},
				Lookup: func(_ context.Context, name string) ([]string, error) {
					if tt.resolve && name == "host.docker.internal" {
						return []string{"192.168.65.254"}, nil
					}
					return nil, errors.New("no such host")
				},
				Route: func() (io.ReadCloser, error) {
					if tt.route == "" {
						return nil, errors.New("open /proc/net/route: no such file")
					}
					return io.NopCloser(strings.NewReader(tt.route)), nil
				},
			}
			if got := HostAddress(context.Background(), e); got != tt.want {
				t.Errorf("HostAddress() = %q, want %q", got, tt.want)
			}
		})
	}
}

// The lookup gets a deadline, so a resolver that never answers cannot hold the
// server's startup.
func TestHostAddress_lookupHasADeadline(t *testing.T) {
	var hadDeadline bool
	e := Env{
		Exists: func(string) bool { return true },
		Lookup: func(ctx context.Context, _ string) ([]string, error) {
			_, hadDeadline = ctx.Deadline()
			return nil, errors.New("timeout")
		},
		Route: func() (io.ReadCloser, error) { return nil, errors.New("none") },
	}
	HostAddress(context.Background(), e)
	if !hadDeadline {
		t.Error("the lookup context has no deadline")
	}
}
