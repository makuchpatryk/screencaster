package netpolicy

import (
	"errors"
	"net/netip"
	"net/url"
	"testing"
)

func TestAllowAddr(t *testing.T) {
	tests := []struct {
		addr string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.255.255.254", true},
		{"::1", true},
		{"10.1.2.3", true},
		{"172.16.0.1", true},
		{"172.31.255.255", true},
		{"192.168.1.10", true},
		{"fc00::1", true},
		{"fd12:3456::1", true},
		{"::ffff:10.0.0.1", true}, // judged as 10.0.0.1
		{"::1%eth0", true},        // a zone does not change the answer
		{"172.32.0.1", false},
		{"172.15.255.255", false},
		{"169.254.169.254", false}, // cloud metadata
		{"fe80::1", false},
		{"0.0.0.0", false},
		{"0.1.2.3", false},
		{"8.8.8.8", false},
		{"2001:4860:4860::8888", false},
		{"100.64.0.1", false}, // CGNAT
		{"224.0.0.1", false},  // multicast
		{"ff02::1", false},
		{"255.255.255.255", false},
		{"::ffff:8.8.8.8", false},
		{"::", false},
	}
	for _, tt := range tests {
		t.Run(tt.addr, func(t *testing.T) {
			if got := AllowAddr(netip.MustParseAddr(tt.addr)); got != tt.want {
				t.Errorf("AllowAddr(%s) = %v, want %v", tt.addr, got, tt.want)
			}
		})
	}
	if AllowAddr(netip.Addr{}) {
		t.Error("AllowAddr(zero Addr) = true, want false")
	}
}

func TestAllowURL(t *testing.T) {
	const host = "172.17.0.1"
	tests := []struct {
		url   string
		hostA string
		ok    bool
	}{
		{"http://localhost:3000/", host, true},
		{"https://LOCALHOST/x?q=1", host, true},
		{"http://localhost.:3000/", host, true}, // trailing dot
		{"http://host.docker.internal:3000/projects", host, true},
		{"http://172.17.0.1:3000/", host, true},
		{"http://127.0.0.1:1/", host, true},
		{"http://[::1]:3000/", host, true},
		{"http://myhost.lan:3000/", "myhost.lan", true}, // hostAddress as a name
		{"http://MyHost.lan./", "myhost.lan", true},
		{"ftp://localhost/", host, false},
		{"file:///etc/passwd", host, false},
		{"http:///path", host, false}, // empty host
		{"http://evil.example/", host, false},
		{"http://localhost.evil.example/", host, false},
		{"http://localhost@evil.example/", host, false}, // the host is evil.example
		{"http://8.8.8.8/", host, false},
		{"http://169.254.169.254/latest/meta-data", host, false},
		{"http://0.0.0.0:3000/", host, false},
		{"http://2130706433/", host, false}, // decimal IP: a name, not on the list
		{"http://[fe80::1]/", host, false},
		{"http://evil.example/", "", false}, // no detected address: no name matches ""
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			u, err := url.Parse(tt.url)
			if err != nil {
				t.Fatal(err)
			}
			err = AllowURL(u, tt.hostA)
			if (err == nil) != tt.ok {
				t.Fatalf("AllowURL(%s) = %v, want ok = %v", tt.url, err, tt.ok)
			}
			if err != nil && !errors.Is(err, ErrRefused) {
				t.Errorf("error %v does not wrap ErrRefused", err)
			}
		})
	}
}
