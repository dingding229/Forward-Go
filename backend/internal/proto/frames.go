package proto

import (
	"encoding/json"
	"errors"

	"github.com/gorilla/websocket"
)

const MaxFrame = 1 << 20

// ReadFrame expects exactly one JSON text frame; the caller must install the
// per-message size limit and read deadline before handing it the connection.
func ReadFrame(c *websocket.Conn, m *Message) error {
	kind, raw, err := c.ReadMessage()
	if err != nil {
		return err
	}
	if kind != websocket.TextMessage {
		return errors.New("只接受 JSON 文本帧")
	}
	return json.Unmarshal(raw, m)
}
