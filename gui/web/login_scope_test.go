package web

import (
	"net/http"
	"testing"
	"testing/fstest"
)

// scopedAPI is an API that wants to know who is asking.
type scopedAPI struct{ login string }

func (s *scopedAPI) WhoAmI() string { return s.login }
func (s *scopedAPI) ForLogin(login string) any {
	c := *s
	c.login = login
	return &c
}

func TestLoginReachesAScopedAPIAndForLoginIsNotServed(t *testing.T) {
	srv, err := New(Config{
		API:           &scopedAPI{},
		Hub:           NewHub(),
		Assets:        fstest.MapFS{"index.html": {Data: []byte("<html><head></head></html>")}},
		AllowedLogins: []string{"kaleb@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{LoginHeader: " kaleb@example.com ", "Content-Type": "application/json", "Origin": "https://holocron.example.ts.net"}
	rec := do(srv, http.MethodPost, "/api/WhoAmI", "[]", hdr)
	if rec.Code != http.StatusOK || rec.Body.String() != "\"kaleb@example.com\"\n" {
		t.Errorf("WhoAmI = %d %q", rec.Code, rec.Body.String())
	}
	// The hand-off method is not part of the API a browser can call.
	if rec := do(srv, http.MethodPost, "/api/ForLogin", `["x"]`, hdr); rec.Code != http.StatusNotFound {
		t.Errorf("ForLogin = %d", rec.Code)
	}
}
