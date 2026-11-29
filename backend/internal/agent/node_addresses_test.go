package agent

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"testing"
)

func TestProbeAddressesUsesActualIPFamilies(t *testing.T) {
	l4, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l4.Close()
	port := l4.Addr().(*net.TCPAddr).Port
	l6, err := net.ListenTCP("tcp6", &net.TCPAddr{IP: net.IPv6loopback, Port: port})
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer l6.Close()
	nets := make(chan string, 2)
	done := make(chan map[string]bool, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing token")
		}
		if r.Method == "POST" {
			var v map[string]bool
			if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
				t.Error(err)
			}
			done <- v
			w.WriteHeader(204)
			return
		}
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		nets <- r.URL.Query().Get("family") + ":" + ip
	})
	s := &http.Server{Handler: handler}
	defer s.Close()
	go s.Serve(l4)
	go s.Serve(l6)
	v4, c4 := familyClient("tcp4")
	defer c4()
	v6, c6 := familyClient("tcp6")
	defer c6()
	probeAddresses(context.Background(), "http://"+net.JoinHostPort("localhost", strconv.Itoa(port))+"/agent/whoami", "fixture", v4, v6, v4)
	if len(nets) != 2 || len(done) != 1 {
		t.Fatal("probe requests were missing")
	}
	got := map[string]bool{<-nets: true, <-nets: true}
	v := <-done
	if !got["4:127.0.0.1"] || !got["6:::1"] || !v["ipv4"] || !v["ipv6"] {
		t.Fatalf("%v %v", got, v)
	}
}
