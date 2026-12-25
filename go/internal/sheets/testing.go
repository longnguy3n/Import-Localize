package sheets

import (
	"context"
	"time"

	"importlocalize/internal/config"
)

// NewFakeClient returns a signed-in client for a Fake served at url.
func NewFakeClient(dir, url string) *Client {
	auth := NewAuth(dir, func(string) {})
	config.WriteJSON(auth.tokenPath(), token{Access: "good", Refresh: "refresh", TokenURI: url + "/token",
		ClientID: "id", ClientSecret: "secret", Expiry: time.Now().Add(time.Hour), ScopeVersion: scopeVersion})
	c := NewClient(auth)
	c.SheetsURL, c.DriveURL = url+"/v4/", url+"/drive/"
	c.Wait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	return c
}
