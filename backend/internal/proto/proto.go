package proto

import "encoding/json"

// Revision is an optional sync/status correlation ID; zero denotes a v1 peer
// that does not echo revisions. Seq is used by report (ack carries it in data).
type Message struct {
	Type     string          `json:"type"`
	Data     json.RawMessage `json:"data"`
	Seq      int64           `json:"seq,omitempty"`
	Revision uint64          `json:"revision,omitempty"`
}

func New(kind string, data any) Message {
	b, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	return Message{Type: kind, Data: b}
}

type Hello struct {
	Version          string `json:"version"`
	CoreVersion      string `json:"core_version"`
	CoreRolling      bool   `json:"core_rolling,omitempty"`
	Arch             string `json:"arch"`
	Hostname         string `json:"hostname"`
	UpgradeSupported bool   `json:"upgrade_supported,omitempty"`
	MergedSupported  bool   `json:"merged_supported,omitempty"`
	LogsSupported    bool   `json:"logs_supported,omitempty"`
	AddressProbes    bool   `json:"address_probes,omitempty"`
	// Stream distinguishes durable outboxes when an agent data volume is replaced.
	Stream string `json:"stream_id,omitempty"`
}

type Rule struct {
	ID              int64    `json:"id"`
	ListenAddr      string   `json:"listen_addr"`
	ListenPort      int      `json:"listen_port"`
	Remote          string   `json:"remote"`
	ExtraRemotes    []string `json:"extra_remotes"`
	Balance         string   `json:"balance"`
	Protocol        string   `json:"protocol"`
	ListenTransport string   `json:"listen_transport"`
	RemoteTransport string   `json:"remote_transport"`
	ConnLog         bool     `json:"conn_log"`
	HealthCheck     bool     `json:"health_check"`
	Failover        bool     `json:"failover"`
}

type Sync struct {
	Rules    []Rule `json:"rules"`
	CoreMode string `json:"core_mode,omitempty"`
}
type Status struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Msg    string `json:"msg"`
}
type Statuses struct {
	Rules []Status `json:"rules"`
}

type System struct {
	CPU       float64 `json:"cpu"`
	MemUsed   int64   `json:"mem_used"`
	MemTotal  int64   `json:"mem_total"`
	Uptime    int64   `json:"uptime"`
	Load1     float64 `json:"load1"`
	CoreProcs int     `json:"core_procs"`
	CoreRSS   int64   `json:"core_rss"`
}
type Traffic struct {
	ID   int64 `json:"id"`
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}
type Report struct {
	Sys          System      `json:"sys"`
	Traffic      []Traffic   `json:"traffic"`
	Conns        []ConnEvent `json:"conns,omitempty"`
	ConnsDropped int64       `json:"conns_dropped,omitempty"`
	Health       []Health    `json:"health,omitempty"`
}
type Ack struct {
	Seq int64 `json:"seq"`
}

// Download URLs may be origin-relative so a node can use its configured proxy or loopback address.
type Upgrade struct {
	Version  string                  `json:"version"`
	AgentSHA string                  `json:"agent_sha256"`
	CoreSHA  string                  `json:"core_sha256"`
	URLs     map[string]DownloadURLs `json:"arch_urls"`
}
type DownloadURLs struct {
	Agent string `json:"agent"`
	Core  string `json:"core"`
}
type UpgradeStatus struct {
	State string `json:"state"`
	Msg   string `json:"msg"`
}

type ConnEvent struct {
	TS      int64  `json:"ts"`
	RuleID  int64  `json:"rule_id"`
	Proto   string `json:"proto"`
	SrcIP   string `json:"src_ip"`
	SrcPort uint16 `json:"src_port"`
}

const MaxConnBatch = 2000
const MaxNodeLogBytes = 512 << 10

type LogsRequest struct {
	ReqID  string `json:"req_id"`
	RuleID int64  `json:"rule_id"`
	Merged bool   `json:"merged,omitempty"`
	Lines  int    `json:"lines"`
}
type NodeLine struct {
	TS     int64  `json:"ts"`
	Source string `json:"source"`
	RuleID int64  `json:"rule_id"`
	Text   string `json:"text"`
}
type LogsResponse struct {
	ReqID string     `json:"req_id"`
	Lines []NodeLine `json:"lines"`
}

const ModePerRule = "per_rule"
const ModeMerged = "merged"
const MaxHealthBatch = 750

func ValidCoreMode(mode string) bool { return mode == ModeMerged || mode == ModePerRule }

type Health struct {
	RuleID   int64  `json:"rule_id"`
	Target   string `json:"target"`
	OK       bool   `json:"ok"`
	Latency  int    `json:"latency_ms"`
	Err      string `json:"err"`
	TS       int64  `json:"ts"`
	Excluded bool   `json:"excluded,omitempty"`
}

func Targets(r Rule) []string { return append([]string{r.Remote}, r.ExtraRemotes...) }
