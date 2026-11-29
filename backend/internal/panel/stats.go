package panel

import (
	"net/http"
	"strconv"
	"time"
)

func (s *server) localHour(t time.Time) time.Time {
	t = t.In(s.zone)
	return t.Add(-time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
}
func (s *server) localDay(t time.Time) time.Time {
	t = t.In(s.zone)
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, s.zone)
}

type overview struct {
	NodeTotal        int64 `json:"node_total"`
	NodeOnline       int   `json:"node_online"`
	RuleTotal        int64 `json:"rule_total"`
	RuleRunning      int64 `json:"rule_running"`
	TrafficUp        int64 `json:"traffic_up"`
	TrafficDown      int64 `json:"traffic_down"`
	TodayUp          int64 `json:"today_up"`
	TodayDown        int64 `json:"today_down"`
	UnhealthyTargets int64 `json:"unhealthy_targets"`
}

func (s *server) overview(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := overview{NodeOnline: len(s.peers)}
	err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM nodes),COUNT(*),COALESCE(SUM(status='running'),0),
	 COALESCE(SUM(traffic_up),0),COALESCE(SUM(traffic_down),0),
 (SELECT COUNT(*) FROM (SELECT DISTINCT hr.node_id,h.target FROM target_health h JOIN rules hr ON hr.id=h.rule_id WHERE h.ok=0 AND hr.enabled=1 AND hr.health_check=1))
 FROM rules`).Scan(&v.NodeTotal, &v.RuleTotal, &v.RuleRunning, &v.TrafficUp, &v.TrafficDown, &v.UnhealthyTargets)
	if err != nil {
		return err
	}
	day := s.localDay(time.Now())
	err = s.db.QueryRow(`SELECT COALESCE(SUM(up),0),COALESCE(SUM(down),0) FROM traffic_hourly WHERE hour_ts>=? AND hour_ts<?`,
		day.Unix(), day.AddDate(0, 0, 1).Unix()).Scan(&v.TodayUp, &v.TodayDown)
	if err != nil {
		return err
	}
	output(w, 200, v)
	return nil
}

type timespan struct {
	first time.Time
	count int
	daily bool
}

func (s *server) span(raw string, now time.Time) (timespan, error) {
	switch raw {
	case "", "24h":
		return timespan{s.localHour(now).Add(-23 * time.Hour), 24, false}, nil
	case "7d":
		return timespan{s.localHour(now).Add(-167 * time.Hour), 168, false}, nil
	case "30d":
		return timespan{s.localDay(now).AddDate(0, 0, -29), 30, true}, nil
	default:
		return timespan{}, bad("range 必须为 24h、7d 或 30d")
	}
}
func (s timespan) at(i int) time.Time {
	if s.daily {
		return s.first.AddDate(0, 0, i)
	}
	return s.first.Add(time.Duration(i) * time.Hour)
}

type point struct {
	T    int64 `json:"t"`
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

func (s *server) traffic(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	now := time.Now()
	span, err := s.span(q.Get("range"), now)
	if err != nil {
		return err
	}
	query := `SELECT h.hour_ts,SUM(h.up),SUM(h.down) FROM traffic_hourly h JOIN rules r ON r.id=h.rule_id WHERE h.hour_ts>=? AND h.hour_ts<?`
	args := []any{max(span.first.Unix(), now.Add(-days(s.settings().TrafficDays)).Unix()), span.at(span.count).Unix()}
	for _, filter := range []struct{ key, col string }{{"node_id", "r.node_id"}, {"rule_id", "h.rule_id"}} {
		if raw := q.Get(filter.key); raw != "" {
			id, err := parseID(raw)
			if err != nil {
				return err
			}
			query += " AND " + filter.col + "=?"
			args = append(args, id)
		}
	}
	rows, err := s.db.Query(query+` GROUP BY h.hour_ts`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]point, span.count)
	byTime := make(map[int64]int, span.count)
	for i := range out {
		out[i].T = span.at(i).Unix()
		byTime[out[i].T] = i
	}
	for rows.Next() {
		var p point
		if err := rows.Scan(&p.T, &p.Up, &p.Down); err != nil {
			return err
		}
		if span.daily {
			p.T = s.localDay(time.Unix(p.T, 0)).Unix()
		}
		if i, ok := byTime[p.T]; ok {
			out[i].Up += p.Up
			out[i].Down += p.Down
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	output(w, 200, out)
	return nil
}

type rank struct {
	RuleID   int64  `json:"rule_id"`
	RuleName string `json:"rule_name"`
	NodeName string `json:"node_name"`
	Up       int64  `json:"up"`
	Down     int64  `json:"down"`
}

func (s *server) top(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	now := time.Now()
	span, err := s.span(q.Get("range"), now)
	if err != nil {
		return err
	}
	limit := 10
	if raw := q.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 {
			return bad("limit 必须为正整数")
		}
	}
	rows, err := s.db.Query(`SELECT r.id,r.name,n.name,SUM(h.up),SUM(h.down) FROM traffic_hourly h
	 JOIN rules r ON r.id=h.rule_id JOIN nodes n ON n.id=r.node_id WHERE h.hour_ts>=? AND h.hour_ts<?
	 GROUP BY r.id ORDER BY SUM(h.up)+SUM(h.down) DESC,r.id LIMIT ?`, max(span.first.Unix(), now.Add(-days(s.settings().TrafficDays)).Unix()), span.at(span.count).Unix(), limit)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]rank, 0)
	for rows.Next() {
		var v rank
		if err := rows.Scan(&v.RuleID, &v.RuleName, &v.NodeName, &v.Up, &v.Down); err != nil {
			return err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	output(w, 200, out)
	return nil
}
