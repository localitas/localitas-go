package client

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// A socket core closes with 4401 was opened with a session or token that
// has ended (signed out, revoked, its person disabled): the client tells its
// "signed_out" listeners, with the code and reason, and does not connect
// again, which core would refuse for as long as it tried. Red before: it
// reconnected after every close.
func TestPubSubWS_ASocketClosedSignedOutIsNotReconnected(t *testing.T) {
	var opened atomic.Int64
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		opened.Add(1)
		conn.WriteJSON(map[string]string{"type": "connected"})
		conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(CloseSignedOut, "signed out"), time.Now().Add(5*time.Second))
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer ts.Close()

	signedOut := make(chan PubSubSignedOut, 1)
	reconnecting := make(chan struct{}, 8)
	ps := NewPubSubWS("ws"+ts.URL[len("http"):]+"/apps/cache/ws/test", "t",
		WithReconnectInterval(50*time.Millisecond), WithMaxReconnectInterval(100*time.Millisecond))
	defer ps.Close()
	ps.On("signed_out", func(data interface{}) {
		if ev, ok := data.(PubSubSignedOut); ok {
			signedOut <- ev
			return
		}
		t.Errorf("signed_out event is a %T, want a PubSubSignedOut", data)
	})
	ps.On("reconnecting", func(interface{}) { reconnecting <- struct{}{} })

	select {
	case ev := <-signedOut:
		if ev.Code != CloseSignedOut || ev.Reason != "signed out" {
			t.Fatalf("signed_out event = %+v, want code %d, reason signed out", ev, CloseSignedOut)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no signed_out event for a socket closed with 4401")
	}
	// A reconnect would come within the interval; ten of them pass.
	select {
	case <-reconnecting:
		t.Fatal("the client connects again after it was signed out")
	case <-time.After(time.Second):
	}
	if n := opened.Load(); n != 1 {
		t.Fatalf("the client opened %d sockets, want the one", n)
	}
}
