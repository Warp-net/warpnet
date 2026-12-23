package main

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/gorilla/websocket"
)

const (
	username    = "warpfone-e2e"
	password    = "TestPass123!"
	callTimeout = 60 * time.Second
)

type bridge struct {
	conn    *websocket.Conn
	session *security.NoiseSession
}

func dial(url string) (*bridge, error) {
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		return nil, err
	}
	key, err := security.GenerateNoiseKey()
	if err != nil {
		return nil, err
	}
	read := func() ([]byte, error) {
		_, frame, err := conn.ReadMessage()
		return frame, err
	}
	write := func(frame []byte) error {
		return conn.WriteMessage(websocket.BinaryMessage, frame)
	}
	session, err := security.NoiseHandshakeInitiator(key, read, write)
	if err != nil {
		return nil, err
	}
	return &bridge{conn: conn, session: session}, nil
}

func (b *bridge) call(path string, body any) (json.RawMessage, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	plain, err := json.Marshal(event.Message{
		Body: raw, MessageId: path, Destination: path, Timestamp: time.Now(), Version: "0.0.0",
	})
	if err != nil {
		return nil, err
	}
	frame, err := b.session.Encrypt(plain)
	if err != nil {
		return nil, err
	}
	if err := b.conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
		return nil, err
	}
	_ = b.conn.SetReadDeadline(time.Now().Add(callTimeout))
	for {
		_, answer, err := b.conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		plain, err := b.session.Decrypt(answer)
		if err != nil {
			return nil, err
		}
		var msg event.Message
		if err := json.Unmarshal(plain, &msg); err != nil {
			return nil, err
		}
		if msg.MessageId != path {
			continue
		}
		var failure event.ResponseError
		if json.Unmarshal(msg.Body, &failure) == nil && failure.Code != 0 {
			return nil, fmt.Errorf("%s: %d %s", path, failure.Code, failure.Message)
		}
		return msg.Body, nil
	}
}

func run(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: probe <ws url> login|devices|unpair|tweet [text]")
	}
	b, err := dial(args[0])
	if err != nil {
		return err
	}
	defer b.conn.Close()

	login, err := b.call(event.PRIVATE_POST_LOGIN, event.LoginEvent{Username: username, Password: password})
	if err != nil {
		return err
	}
	var info domain.AuthNodeInfo
	if err := json.Unmarshal(login, &info); err != nil {
		return err
	}

	switch args[1] {
	case "login":
		fmt.Println(string(login))
	case "devices":
		devices, err := b.call(event.PRIVATE_GET_DEVICES, struct{}{})
		if err != nil {
			return err
		}
		fmt.Println(string(devices))
	case "unpair":
		raw, err := b.call(event.PRIVATE_GET_DEVICES, struct{}{})
		if err != nil {
			return err
		}
		var list event.GetDevicesResponse
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		for _, device := range list.Devices {
			if _, err := b.call(event.PRIVATE_DELETE_DEVICE, map[string]string{"node_id": device.NodeId}); err != nil {
				return err
			}
		}
	case "tweet":
		if len(args) < 3 {
			return errors.New("tweet text is missing")
		}
		tweet, err := b.call(event.PRIVATE_POST_TWEET, domain.Tweet{
			CreatedAt: time.Now(), UserId: info.UserId, Username: username, Text: args[2],
		})
		if err != nil {
			return err
		}
		fmt.Println(string(tweet))
	default:
		return fmt.Errorf("unknown command %q", args[1])
	}
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "probe:", err)
		os.Exit(1)
	}
}
