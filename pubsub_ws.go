package client

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// PubSubWS is a real-time WebSocket client for Localitas DurablePubSub.
// It provides automatic reconnection with exponential backoff, cursor-based
// message delivery (no missed messages), and thread-safe operation.
//
// On disconnect the client re-subscribes to all channels, resuming from
// each consumer's last cursor position on the server side.
//
// Usage:
//
//	ps := c.Cache("my-cache").Subscribe("notifications", "worker-1", func(msg client.PubSubMessage) {
//	    fmt.Println("got:", msg.Value)
//	})
//	ps.Publish("events", `{"type":"click"}`)
//	ps.On("connected", func(_ interface{}) { fmt.Println("connected") })
//	defer ps.Close()
type PubSubWS struct {
	url   string
	token string

	reconnectInterval    time.Duration
	maxReconnectInterval time.Duration
	batchSize            int

	mu                sync.Mutex
	conn              *websocket.Conn
	subscriptions     map[string]subscription
	listeners         map[string][]func(interface{})
	reconnectAttempts int
	intentionalClose  bool
	done              chan struct{}
}

type subscription struct {
	consumer string
	callback func(PubSubMessage)
	// A watch keeps no cursor on the server: the client remembers the last
	// message it got (after) and resumes after it on reconnect. fromLatest
	// holds until the server names the point a latest-watch started at.
	watch      bool
	after      int64
	fromLatest bool
}

// request is the action that (re)starts the subscription on a connection.
func (s subscription) request(channel string, batchSize int) wsOutgoing {
	if !s.watch {
		return wsOutgoing{Action: "subscribe", Channel: channel, Consumer: s.consumer, Count: batchSize}
	}
	return wsOutgoing{Action: "watch", Channel: channel, Seq: s.after, FromLatest: s.fromLatest, Count: batchSize}
}

// wsOutgoing is the JSON envelope sent to the server.
type wsOutgoing struct {
	Action        string `json:"action"`
	Channel       string `json:"channel,omitempty"`
	Consumer      string `json:"consumer,omitempty"`
	Count         int    `json:"count,omitempty"`
	Value         string `json:"value,omitempty"`
	Group         string `json:"group,omitempty"`
	Seq           int64  `json:"seq,omitempty"`
	MaxSize       int    `json:"max_size,omitempty"`
	MaxAgeSeconds int    `json:"max_age_seconds,omitempty"`
	FromLatest    bool   `json:"from_latest,omitempty"`
}

// wsIncoming is the JSON envelope received from the server.
type wsIncoming struct {
	Type    string `json:"type"`
	Channel string `json:"channel,omitempty"`
	Seq     int64  `json:"seq,omitempty"`
	Value   string `json:"value,omitempty"`
}

// PubSubWSOption configures a PubSubWS client.
type PubSubWSOption func(*PubSubWS)

// WithReconnectInterval sets the base reconnect delay (default 2s).
func WithReconnectInterval(d time.Duration) PubSubWSOption {
	return func(ps *PubSubWS) { ps.reconnectInterval = d }
}

// WithMaxReconnectInterval sets the reconnect backoff cap (default 30s).
func WithMaxReconnectInterval(d time.Duration) PubSubWSOption {
	return func(ps *PubSubWS) { ps.maxReconnectInterval = d }
}

// WithBatchSize sets the default message batch size for subscribe reads (default 50).
func WithBatchSize(n int) PubSubWSOption {
	return func(ps *PubSubWS) { ps.batchSize = n }
}

// PubSubPublishWSOption configures a single Publish call.
type PubSubPublishWSOption func(*wsOutgoing)

// WithMaxSize bounds the channel by message count on publish.
func WithMaxSize(n int) PubSubPublishWSOption {
	return func(msg *wsOutgoing) { msg.MaxSize = n }
}

// WithMaxAgeSeconds auto-expires messages older than n seconds on publish.
func WithMaxAgeSeconds(n int) PubSubPublishWSOption {
	return func(msg *wsOutgoing) { msg.MaxAgeSeconds = n }
}

// NewPubSubWS creates a WebSocket pub/sub client for the socket at wsURL
// and connects immediately; the token is sent on the handshake. Apps use
// CacheRef.Socket (or Subscribe, Watch, WatchLatest), which builds the URL
// from the client's core URL; this form is for tests and tools.
func NewPubSubWS(wsURL, token string, opts ...PubSubWSOption) *PubSubWS {
	ps := &PubSubWS{
		url:                  wsURL,
		token:                token,
		reconnectInterval:    2 * time.Second,
		maxReconnectInterval: 30 * time.Second,
		batchSize:            50,
		subscriptions:        make(map[string]subscription),
		listeners:            make(map[string][]func(interface{})),
		done:                 make(chan struct{}),
	}
	for _, o := range opts {
		o(ps)
	}
	ps.connect()
	return ps
}

// Subscribe registers a callback for messages on a channel. The consumer ID
// is used for server-side cursor tracking so no messages are missed across
// reconnects. Only one subscription per channel is active at a time.
func (ps *PubSubWS) Subscribe(channel, consumer string, callback func(PubSubMessage)) {
	ps.start(channel, subscription{consumer: consumer, callback: callback})
}

// Watch calls callback with each message published to channel after
// afterSeq, as the server's node applies it: no cursor is kept and the
// cluster is asked for nothing. To miss nothing a later action publishes,
// note the channel's LastSeq (PubSubRef.LastSeq) before the action and
// watch after it. A reconnect resumes after the last message delivered.
// One subscription or watch per channel is active at a time.
func (ps *PubSubWS) Watch(channel string, afterSeq int64, callback func(PubSubMessage)) {
	ps.start(channel, subscription{callback: callback, watch: true, after: afterSeq})
}

// WatchLatest is Watch from the channel's newest message when the watch
// starts: only what is published from then on.
func (ps *PubSubWS) WatchLatest(channel string, callback func(PubSubMessage)) {
	ps.start(channel, subscription{callback: callback, watch: true, fromLatest: true})
}

func (ps *PubSubWS) start(channel string, sub subscription) {
	ps.mu.Lock()
	ps.subscriptions[channel] = sub
	conn := ps.conn
	ps.mu.Unlock()

	if conn != nil {
		ps.send(conn, sub.request(channel, ps.batchSize))
	}
}

// Unsubscribe removes the subscription for a channel.
func (ps *PubSubWS) Unsubscribe(channel string) {
	ps.mu.Lock()
	delete(ps.subscriptions, channel)
	conn := ps.conn
	ps.mu.Unlock()

	if conn != nil {
		ps.send(conn, wsOutgoing{Action: "unsubscribe", Channel: channel})
	}
}

// Publish sends a message to a channel. Optional PubSubPublishWSOption values
// can set max_size or max_age_seconds retention policies. A message is
// text: one that is not valid UTF-8 is not sent, and the "error" event
// gets ErrNotText.
func (ps *PubSubWS) Publish(channel, value string, opts ...PubSubPublishWSOption) {
	if err := checkTexts("a message", channel, value); err != nil {
		ps.emit("error", err)
		return
	}
	msg := wsOutgoing{Action: "publish", Channel: channel, Value: value}
	for _, o := range opts {
		o(&msg)
	}

	ps.mu.Lock()
	conn := ps.conn
	ps.mu.Unlock()

	if conn != nil {
		ps.send(conn, msg)
	}
}

// Ack acknowledges a consumer group message by sequence number.
func (ps *PubSubWS) Ack(channel, group string, seq int64) {
	ps.mu.Lock()
	conn := ps.conn
	ps.mu.Unlock()

	if conn != nil {
		ps.send(conn, wsOutgoing{Action: "ack", Channel: channel, Group: group, Seq: seq})
	}
}

// On registers an event listener. Supported events: "connected",
// "disconnected", "error", "reconnecting", "message", "published",
// "subscribed", "unsubscribed", "acked", "signed_out". A "reconnecting"
// listener receives a PubSubReconnect; a "signed_out" one a PubSubSignedOut,
// when core closes the socket because the session or token it was opened
// with has ended (CloseSignedOut): the client does not connect again.
func (ps *PubSubWS) On(event string, callback func(interface{})) {
	ps.mu.Lock()
	ps.listeners[event] = append(ps.listeners[event], callback)
	ps.mu.Unlock()
}

// Close disconnects from the server without auto-reconnecting.
func (ps *PubSubWS) Close() {
	ps.mu.Lock()
	ps.intentionalClose = true
	conn := ps.conn
	ps.conn = nil
	ps.mu.Unlock()

	if conn != nil {
		conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		conn.Close()
	}
}

// connect dials the WebSocket server in a background goroutine.
func (ps *PubSubWS) connect() {
	u := ps.url
	if ps.token != "" {
		parsed, err := url.Parse(u)
		if err == nil {
			q := parsed.Query()
			q.Set("token", ps.token)
			parsed.RawQuery = q.Encode()
			u = parsed.String()
		}
	}

	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}

	header := http.Header{}
	if ps.token != "" {
		header.Set("Authorization", "Bearer "+ps.token)
	}

	conn, _, err := dialer.Dial(u, header)
	if err != nil {
		ps.emit("error", err)
		ps.scheduleReconnect()
		return
	}

	ps.mu.Lock()
	ps.conn = conn
	ps.reconnectAttempts = 0

	subs := make(map[string]subscription, len(ps.subscriptions))
	for ch, sub := range ps.subscriptions {
		subs[ch] = sub
	}
	ps.mu.Unlock()

	// "connected" is emitted for the server's greeting (readLoop), once per
	// connection: emitted here as well it fired twice on every reconnect, and
	// on the first connection before NewPubSubWS returned, where no listener
	// could see it.

	for ch, sub := range subs {
		ps.send(conn, sub.request(ch, ps.batchSize))
	}

	go ps.readLoop(conn)
}

// readLoop reads messages from the WebSocket until the connection closes.
func (ps *PubSubWS) readLoop(conn *websocket.Conn) {
	defer func() {
		conn.Close()

		ps.mu.Lock()
		if ps.conn == conn {
			ps.conn = nil
		}
		intentional := ps.intentionalClose
		ps.mu.Unlock()

		ps.emit("disconnected", nil)

		if !intentional {
			ps.scheduleReconnect()
		}
	}()

	for {
		_, data, err := conn.ReadMessage()
		var closed *websocket.CloseError
		if errors.As(err, &closed) && closed.Code == CloseSignedOut {
			// The session or token it was opened with has ended: connecting
			// again would be refused for as long as it tried.
			ps.mu.Lock()
			ps.intentionalClose = true
			ps.mu.Unlock()
			ps.emit("signed_out", PubSubSignedOut{Code: closed.Code, Reason: closed.Text})
			return
		}
		if err != nil {
			return
		}

		var msg wsIncoming
		if json.Unmarshal(data, &msg) != nil {
			continue
		}

		ps.emit(msg.Type, msg)

		if msg.Type == "subscribed" && msg.Channel != "" {
			ps.mu.Lock()
			if sub, ok := ps.subscriptions[msg.Channel]; ok && sub.watch && sub.fromLatest {
				sub.after, sub.fromLatest = msg.Seq, false
				ps.subscriptions[msg.Channel] = sub
			}
			ps.mu.Unlock()
		}

		if msg.Type == "message" && msg.Channel != "" {
			ps.mu.Lock()
			sub, ok := ps.subscriptions[msg.Channel]
			if ok && sub.watch {
				// A resumed watch may resend what was delivered before the
				// connection dropped.
				if msg.Seq <= sub.after {
					ps.mu.Unlock()
					continue
				}
				sub.after = msg.Seq
				ps.subscriptions[msg.Channel] = sub
			}
			ps.mu.Unlock()

			if ok && sub.callback != nil {
				sub.callback(PubSubMessage{
					Seq:   msg.Seq,
					Value: msg.Value,
				})
			}
		}
	}
}

// CloseSignedOut is the close code of a socket core closed because the
// session or token it was opened with has ended (signed out, revoked, its
// person disabled): sign in again rather than connect again.
const CloseSignedOut = 4401

// PubSubSignedOut is what a "signed_out" listener receives: the close code
// (CloseSignedOut) and core's reason.
type PubSubSignedOut struct {
	Code   int
	Reason string
}

// PubSubReconnect is what a "reconnecting" listener receives: the attempt
// about to be made and how long the client waits before making it.
type PubSubReconnect struct {
	Attempt int
	Delay   time.Duration
}

// scheduleReconnect waits with exponential backoff then reconnects.
func (ps *PubSubWS) scheduleReconnect() {
	ps.mu.Lock()
	if ps.intentionalClose {
		ps.mu.Unlock()
		return
	}
	ps.reconnectAttempts++
	attempt := ps.reconnectAttempts

	delay := time.Duration(float64(ps.reconnectInterval) * math.Pow(1.5, float64(attempt-1)))
	if delay >= ps.maxReconnectInterval {
		delay = ps.maxReconnectInterval
		ps.reconnectAttempts = 0
	}
	ps.mu.Unlock()

	ps.emit("reconnecting", PubSubReconnect{Attempt: attempt, Delay: delay})

	time.AfterFunc(delay, func() {
		ps.mu.Lock()
		intentional := ps.intentionalClose
		ps.mu.Unlock()
		if !intentional {
			ps.connect()
		}
	})
}

// send marshals and writes a message to the WebSocket connection.
func (ps *PubSubWS) send(conn *websocket.Conn, msg wsOutgoing) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	conn.WriteMessage(websocket.TextMessage, data)
}

// emit dispatches an event to registered listeners.
func (ps *PubSubWS) emit(event string, data interface{}) {
	ps.mu.Lock()
	cbs := make([]func(interface{}), len(ps.listeners[event]))
	copy(cbs, ps.listeners[event])
	ps.mu.Unlock()

	for _, cb := range cbs {
		cb(data)
	}
}
