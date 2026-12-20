package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A notification asked to be pushed says so to core, which pushes it to
// each of its people's Pushover; one that names no delivery sends none.
func TestCreateNotification_SendsItsDelivery(t *testing.T) {
	var sent []map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		sent = append(sent, body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	c := New(srv.URL).WithToken("t")

	if err := c.CreateNotification(t.Context(), CreateNotificationRequest{Title: "Backup failed", Delivery: DeliveryPush, To: &NotificationRecipient{Admins: true}}); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateNotification(t.Context(), CreateNotificationRequest{Title: "Backup done"}); err != nil {
		t.Fatal(err)
	}
	if string(sent[0]["delivery"]) != `"push"` {
		t.Fatalf("a notification to push sent %s", sent[0]["delivery"])
	}
	if _, ok := sent[1]["delivery"]; ok {
		t.Fatalf("a notification naming no delivery sent one: %s", sent[1]["delivery"])
	}
}
