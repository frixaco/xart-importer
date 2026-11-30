package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// cdp is a minimal Chrome DevTools Protocol client on the browser endpoint.
// Page commands go through flattened sessions (sessionId on each message).
type cdp struct {
	conn    *websocket.Conn
	id      atomic.Int64
	mu      sync.Mutex
	pending map[int64]chan cdpMsg
	onEvent func(cdpMsg) // called from the read loop; must not block
}

type cdpMsg struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func browserWS(base string) (string, error) {
	c := http.Client{Timeout: 3 * time.Second}
	res, err := c.Get(base + "/json/version")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		return "", err
	}
	return v.WS, nil
}

// connectBrowser attaches to Helium's CDP endpoint. When Helium is not running,
// it starts Helium with the debugging port. A Helium that runs without the port
// cannot be attached to, so that is an error for the user to fix.
func connectBrowser(ctx context.Context, base string, port int) (*cdp, error) {
	ws, err := browserWS(base)
	if err != nil {
		running, serr := startHelium(port)
		if running {
			return nil, fmt.Errorf("Helium runs without remote debugging. Quit Helium, then run this again (it starts Helium with --remote-debugging-port=%d)", port)
		}
		if serr != nil {
			return nil, serr
		}
		fmt.Println("Starting Helium with remote debugging…")
		for i := 0; i < 60 && err != nil; i++ {
			time.Sleep(500 * time.Millisecond)
			ws, err = browserWS(base)
		}
		if err != nil {
			return nil, fmt.Errorf("Helium did not open %s: %w", base, err)
		}
	}
	conn, _, err := websocket.Dial(ctx, ws, nil)
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(512 << 20)
	c := &cdp{conn: conn, pending: map[int64]chan cdpMsg{}}
	go c.readLoop()
	return c, nil
}

func (c *cdp) readLoop() {
	for {
		_, data, err := c.conn.Read(context.Background())
		if err != nil {
			c.mu.Lock()
			for id, ch := range c.pending {
				ch <- cdpMsg{ID: id, Error: &struct {
					Message string `json:"message"`
				}{"connection closed: " + err.Error()}}
				delete(c.pending, id)
			}
			c.mu.Unlock()
			return
		}
		var m cdpMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m.ID != 0 {
			c.mu.Lock()
			ch := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		} else if c.onEvent != nil {
			c.onEvent(m)
		}
	}
}

func (c *cdp) call(ctx context.Context, session, method string, params, out any) error {
	id := c.id.Add(1)
	ch := make(chan cdpMsg, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	if params == nil {
		params = struct{}{}
	}
	p, _ := json.Marshal(params)
	msg, _ := json.Marshal(cdpMsg{ID: id, Method: method, Params: p, SessionID: session})
	if err := c.conn.Write(ctx, websocket.MessageText, msg); err != nil {
		return err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func (c *cdp) close() { c.conn.Close(websocket.StatusNormalClosure, "") }
