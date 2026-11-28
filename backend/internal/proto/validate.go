package proto

import (
	"encoding/json"
	"errors"
	"net"
	"regexp"
	"strconv"
	"strings"
)

const MaxRules = 1000

var dnsLabel = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
var transportPattern = regexp.MustCompile(`^[A-Za-z0-9;=/.,:_-]*$`)
var balancePattern = regexp.MustCompile(`^(roundrobin|iphash):[ ]*[0-9]+(?:[ ]*,[ ]*[0-9]+)*$`)

func validRemote(v string) bool {
	h, p, err := net.SplitHostPort(v)
	if err != nil || h == "" {
		return false
	}
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil || n == 0 || strings.TrimLeft(p, "0123456789") != "" {
		return false
	}
	if net.ParseIP(h) != nil {
		return strings.HasPrefix(v, "[") == strings.Contains(h, ":")
	}
	if strings.HasPrefix(v, "[") {
		return false
	}
	h = strings.TrimSuffix(h, ".")
	if len(h) > 253 || strings.Contains(h, ".") && strings.Trim(h, "0123456789.") == "" {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}
func ValidateRule(r Rule) error {
	if net.ParseIP(r.ListenAddr) == nil || r.ListenPort < 1 || r.ListenPort > 65535 {
		return errors.New("监听 IP 或端口无效")
	}
	if !validRemote(r.Remote) {
		return errors.New("目标地址必须为合法 host:port")
	}
	for _, v := range r.ExtraRemotes {
		if !validRemote(v) {
			return errors.New("备用目标必须为合法 host:port")
		}
	}
	if r.Failover && (!r.HealthCheck || len(r.ExtraRemotes) == 0) {
		return errors.New("故障转移需要开启健康检查并配置备用目标")
	}
	switch r.Protocol {
	case "tcp", "udp", "tcp+udp":
	default:
		return errors.New("协议必须为 tcp、udp 或 tcp+udp")
	}
	if r.Balance != "" && !balancePattern.MatchString(r.Balance) {
		return errors.New("负载均衡只能使用 roundrobin 或 iphash 及数字权重")
	}
	if !transportPattern.MatchString(r.ListenTransport) || !transportPattern.MatchString(r.RemoteTransport) {
		return errors.New("传输层配置包含非法字符")
	}
	if b, _ := json.Marshal(r); len(b) > 950 {
		return errors.New("单条转发配置过长")
	}
	return nil
}

// A fixed taxonomy avoids leaking resolver diagnostics or arbitrary peer text.
func ValidHealthError(ok bool, detail string) bool {
	if ok {
		return detail == ""
	}
	switch detail {
	case "timeout", "refused", "dns", "unreachable", "connect":
		return true
	}
	return false
}
