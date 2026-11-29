package panel

import (
	"database/sql"
	"net/http"
	"net/netip"
)

func (s *server) enrichNodeIP(n *node) {
	// Older peers only have the WebSocket source. Never copy that address
	// into the opposite family, or replace a separately probed address.
	if ip, err := netip.ParseAddr(n.IP); !n.addressProbes && err == nil && ip.Zone() == "" {
		ip = ip.Unmap()
		if ip.Is4() && n.IPv4 == "" {
			n.IPv4 = ip.String()
		} else if ip.Is6() && n.IPv6 == "" {
			n.IPv6 = ip.String()
		}
	}
	n.IPGeo = s.geo.Lookup(n.IP)
	n.IPv4Geo = s.geo.Lookup(n.IPv4)
	n.IPv6Geo = s.geo.Lookup(n.IPv6)
}

func (s *server) agentWhoami(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		return &apiError{405, "不支持此请求方法"}
	}
	w.Header().Set("Cache-Control", "no-store")
	token := bearer(r)
	if len(token) != 32 {
		return &apiError{401, "节点令牌无效"}
	}
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		family := q.Get("family")
		if len(q) != 1 || len(q["family"]) != 1 || (family != "4" && family != "6") {
			return bad("family 必须为 4 或 6")
		}
		v, err := netip.ParseAddr(s.clientIP(r))
		if err != nil || v.Zone() != "" || v.Unmap().Is4() != (family == "4") {
			id, err := s.nodeForToken(token)
			if err != nil {
				return err
			}
			if id == 0 {
				return &apiError{401, "节点令牌无效"}
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		column := "ipv4"
		if family == "6" {
			column = "ipv6"
		}
		result, err := s.db.ExecContext(r.Context(), `UPDATE nodes SET `+column+`=? WHERE token=?`, v.Unmap().String(), token)
		return whoamiResult(w, result, err, v.Unmap().String())
	}
	if r.URL.RawQuery != "" {
		return bad("不支持查询参数")
	}
	var in struct {
		IPv4 *bool `json:"ipv4"`
		IPv6 *bool `json:"ipv6"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128)
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if in.IPv4 == nil || in.IPv6 == nil {
		return bad("必须提供两种地址族的探测结果")
	}
	result, err := s.db.ExecContext(r.Context(), `UPDATE nodes SET address_probes=1, ipv4=CASE WHEN ? THEN ipv4 ELSE '' END, ipv6=CASE WHEN ? THEN ipv6 ELSE '' END WHERE token=?`, *in.IPv4, *in.IPv6, token)
	return whoamiResult(w, result, err, "")
}

func whoamiResult(w http.ResponseWriter, result sql.Result, err error, ip string) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return &apiError{401, "节点令牌无效"}
	}
	if ip == "" {
		w.WriteHeader(http.StatusNoContent)
	} else {
		output(w, http.StatusOK, map[string]string{"ip": ip})
	}
	return nil
}
