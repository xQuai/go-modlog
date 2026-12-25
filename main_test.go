package main

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/joeyak/go-twitch-eventsub/v3"
)

// Token manager with an access token twitch does not accept anymore
func staleTokenManager(file string) *TokenManager {
	m := NewTokenManager("client", "", file)
	m.tok = storedToken{AccessToken: "stale", RefreshToken: "refresh", UserID: "42", ExpiresAt: time.Now().Add(time.Hour)}
	return m
}

func TestSubscribeRefreshesOnceOnUnauthorized(t *testing.T) {
	f := &fakeTwitch{refreshValid: true}
	file := setupFakeTwitch(t, f)
	f.validToken.Store("other")
	m := staleTokenManager(file)

	webhooks := map[string]string{"1": "a", "2": "b", "3": "c"}
	subscribeAll(context.Background(), context.Background(), m, "session", webhooks)

	if n := f.refreshes.Load(); n != 1 {
		t.Errorf("expected 1 refresh, got %d", n)
	}
	if n := f.subscriptions.Load(); n != 3 {
		t.Errorf("expected 3 subscriptions, got %d", n)
	}
}

// Twitch closes a connection without subscription after 10 seconds. A device code flow
// started from subscribeAll must not be cancelled with it, or every connection logs a new code.
func TestDeviceFlowSurvivesClosedConnection(t *testing.T) {
	f := &fakeTwitch{pollsUntilAuthorized: 1}
	file := setupFakeTwitch(t, f)
	f.validToken.Store("other")
	m := staleTokenManager(file)

	connCtx, closeConn := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, closeConn)
	authCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	subscribeAll(connCtx, authCtx, m, "session", map[string]string{"1": "a"})

	if m.AccessToken() != "device-access" {
		t.Errorf("device code flow did not finish, token %q", m.AccessToken())
	}
	if n := f.subscriptions.Load(); n != 0 {
		t.Errorf("expected no subscription on the closed connection, got %d", n)
	}
}

func TestRefreshIfStaleSkipsReplacedToken(t *testing.T) {
	f := &fakeTwitch{refreshValid: true}
	file := setupFakeTwitch(t, f)
	m := staleTokenManager(file)

	if err := m.RefreshIfStale(context.Background(), "older"); err != nil {
		t.Fatal(err)
	}
	if n := f.refreshes.Load(); n != 0 {
		t.Errorf("token was already replaced, expected no refresh, got %d", n)
	}
}

func TestHandleModerateKeepsOrderAndTimestamp(t *testing.T) {
	fake := &fakeWebhook{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	sender := newTestSender()

	base := time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)
	actions := []string{"ban", "unban", "mod", "unmod", "vip", "unvip"}
	for i, action := range actions {
		event := `{"broadcaster_user_id":"1","broadcaster_user_login":"chan","action":"` + action + `"}`
		meta := twitch.MessageMetadata{MessageTimestamp: base.Add(time.Duration(i) * time.Second)}
		handleModerate(event, meta, map[string]string{"1": srv.URL}, sender)
	}
	handleModerate(`not json`, twitch.MessageMetadata{}, map[string]string{"1": srv.URL}, sender)
	sender.Close(5 * time.Second)

	fake.mu.Lock()
	defer fake.mu.Unlock()
	var got []string
	for _, r := range fake.requests {
		for _, e := range r.Embeds {
			got = append(got, ptrValue(e.Title))
			if i := len(got) - 1; ptrValue(e.Timestamp) != base.Add(time.Duration(i)*time.Second).Format(time.RFC3339) {
				t.Errorf("embed %d: unexpected timestamp %q", i, ptrValue(e.Timestamp))
			}
		}
	}
	if len(got) != len(actions) {
		t.Fatalf("expected %d embeds, got %d: %v", len(actions), len(got), got)
	}
	for i, title := range got {
		if want := buildEmbed(twitch.EventChannelModerate{Action: actions[i]}).Title; title != ptrValue(want) {
			t.Errorf("embed %d: got %q, want %q", i, title, ptrValue(want))
		}
	}
}
