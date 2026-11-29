package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func familyClient(network string) (*http.Client, func()) {
	d := &net.Dialer{Timeout: 4 * time.Second}
	t := &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		return d.DialContext(ctx, network, addr)
	}, DisableKeepAlives: true}
	if network == "tcp" {
		t.Proxy = http.ProxyFromEnvironment
	}
	return &http.Client{Transport: t, Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // never forward a node token to a redirect
	}}, t.CloseIdleConnections
}

func refreshAddresses(ctx context.Context, endpoint, token string) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return
	}
	if u.Scheme == "wss" {
		u.Scheme = "https"
	} else {
		u.Scheme = "http"
	}
	u.Path = strings.TrimSuffix(u.Path, "/api/agent/ws") + "/agent/whoami"
	v4, close4 := familyClient("tcp4")
	v6, close6 := familyClient("tcp6")
	fallback, closeFallback := familyClient("tcp")
	defer close4()
	defer close6()
	defer closeFallback()
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for ctx.Err() == nil {
		probeAddresses(ctx, u.String(), token, v4, v6, fallback)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func probeAddresses(ctx context.Context, endpoint, token string, v4, v6, fallback *http.Client) {
	probe := func(client *http.Client, family string) bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?family="+family, nil)
		if err != nil {
			return false
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	}
	result := make(chan bool, 1)
	go func() { result <- probe(v4, "4") }()
	ok6 := probe(v6, "6")
	ok4 := <-result
	if ctx.Err() != nil {
		return
	}
	client := fallback
	if ok4 {
		client = v4
	} else if ok6 {
		client = v6
	}
	raw, _ := json.Marshal(map[string]bool{"ipv4": ok4, "ipv6": ok6})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if res, err := client.Do(req); err == nil {
		res.Body.Close()
	}
}
