package integration

import (
	"net/http"
	"strings"
	"testing"
)

func TestLoginLogoutAndCookie(t *testing.T) {
	e := newEnv(t)
	c := e.signup("alice", true)

	// The cookie we got at signup must be HttpOnly + Secure + SameSite=Lax.
	ck := c.cookie
	if !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" {
		t.Fatalf("cookie flags wrong: %+v", ck)
	}

	var me struct {
		User struct {
			Username string
			IsAdmin  bool `json:"is_admin"`
		}
		Spaces []space
	}
	c.mustStatus(c.do("GET", "/api/me", nil), 200).JSON(&me)
	if me.User.Username != "alice" || !me.User.IsAdmin || len(me.Spaces) != 2 || me.Spaces[0].Kind != "personal" {
		t.Fatalf("unexpected /api/me: %+v", me)
	}

	c.mustStatus(c.do("POST", "/api/auth/logout", nil), 204)
	// The old cookie must no longer work: the session row is gone.
	r := c.do("GET", "/api/me", nil)
	if r.StatusCode != 401 || r.Code() != "unauthenticated" {
		t.Fatalf("after logout: %d %s", r.StatusCode, r.Body)
	}
}

func TestLoginFailuresLookIdentical(t *testing.T) {
	e := newEnv(t)
	e.signup("alice", false)
	anon := &client{e: e}

	wrongPw := anon.login("alice", "nope")
	noUser := anon.login("nobody", "nope")
	if wrongPw.StatusCode != 401 || noUser.StatusCode != 401 || wrongPw.Code() != "invalid_credentials" {
		t.Fatalf("got %d/%d %s", wrongPw.StatusCode, noUser.StatusCode, wrongPw.Body)
	}
	if string(wrongPw.Body) != string(noUser.Body) {
		t.Fatalf("responses differ: %s vs %s", wrongPw.Body, noUser.Body)
	}
	if anon.cookie != nil {
		t.Fatal("failed login set a cookie")
	}
}

func TestLoginRateLimit(t *testing.T) {
	e := newEnv(t)
	e.signup("alice", false) // consumes 1 of 5 tokens for alice
	anon := &client{e: e}
	var last resp
	for i := 0; i < 6; i++ {
		last = anon.login("alice", "wrong")
	}
	if last.StatusCode != 429 || last.Code() != "rate_limited" {
		t.Fatalf("want 429 rate_limited, got %d %s", last.StatusCode, last.Body)
	}
	// Even the right password is refused while limited.
	if r := anon.login("alice", "password-alice"); r.StatusCode != 429 {
		t.Fatalf("right password while limited: %d", r.StatusCode)
	}
}

func TestCSRF(t *testing.T) {
	e := newEnv(t)
	c := e.signup("alice", false)
	body := `{"parent_id":"` + c.personalRoot().String() + `","name":"x"}`

	cases := []struct {
		name string
		hdr  map[string]string
		want int
	}{
		{"no header", map[string]string{"Origin": origin}, 403},
		{"wrong header value", map[string]string{"X-Cubby-CSRF": "0", "Origin": origin}, 403},
		{"foreign origin", map[string]string{"X-Cubby-CSRF": "1", "Origin": "https://evil.example"}, 403},
		{"header and origin ok", map[string]string{"X-Cubby-CSRF": "1", "Origin": origin}, 201},
	}
	for _, tc := range cases {
		r := c.raw("POST", "/api/folders", strings.NewReader(body), tc.hdr)
		if r.StatusCode != tc.want {
			t.Errorf("%s: got %d (%s), want %d", tc.name, r.StatusCode, r.Body, tc.want)
		} else if tc.want == 403 && r.Code() != "csrf" {
			t.Errorf("%s: code %q", tc.name, r.Code())
		}
	}
	// Login itself is also CSRF-protected.
	anon := &client{e: e}
	r := anon.raw("POST", "/api/auth/login", strings.NewReader(`{"username":"alice","password":"password-alice"}`), nil)
	if r.StatusCode != 403 {
		t.Errorf("login without csrf header: %d", r.StatusCode)
	}
}

func TestUnauthenticated(t *testing.T) {
	e := newEnv(t)
	anon := &client{e: e}
	for _, p := range []string{"/api/me", "/api/nodes/00000000-0000-0000-0000-000000000000"} {
		if r := anon.do("GET", p, nil); r.StatusCode != 401 {
			t.Errorf("%s: %d", p, r.StatusCode)
		}
	}
	if r := anon.do("POST", "/api/uploads", map[string]any{}); r.StatusCode != 401 {
		t.Errorf("uploads unauthenticated: %d", r.StatusCode)
	}
	anon.mustStatus(anon.do("GET", "/api/healthz", nil), 200)
}
