package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"forward-go/internal/proto"
	"github.com/gorilla/websocket"
)

func TestWebsocketAdmissionAndReplacement(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	w := request(t, h, "POST", "/api/nodes", token, `{"name":"N"}`, 201)
	var n node
	if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil {
		t.Fatal(err)
	}
	live := httptest.NewServer(h)
	defer live.Close()
	endpoint := "ws" + strings.TrimPrefix(live.URL, "http") + "/api/agent/ws"
	dial := func() *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial(endpoint, http.Header{"Authorization": {"Bearer " + n.Token}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		return c
	}
	sayHello := func(c *websocket.Conn) {
		t.Helper()
		if err := c.WriteJSON(proto.New("hello", proto.Hello{Version: "0.2.0", Arch: "amd64"})); err != nil {
			t.Fatal(err)
		}
		var m proto.Message
		if err := c.ReadJSON(&m); err != nil || m.Type != "sync" {
			t.Fatal(m, err)
		}
	}
	closed := func(c *websocket.Conn) {
		t.Helper()
		if _, _, err := c.ReadMessage(); err == nil {
			t.Fatal("connection was not closed")
		}
	}
	c := dial()
	c.WriteJSON(proto.New("report", proto.Report{}))
	closed(c)
	c = dial()
	c.WriteMessage(websocket.TextMessage, []byte(strings.Repeat("x", proto.MaxFrame+1)))
	closed(c)
	c = dial()
	sayHello(c)
	second := dial()
	sayHello(second)
	closed(c)
	second.WriteJSON(proto.New("bogus", struct{}{}))
	closed(second)
}
