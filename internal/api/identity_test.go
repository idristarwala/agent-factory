package api_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestActorsTokensStandingAndReviewQueueAPI(t *testing.T) {
	f, srv, token := startAPI(t, "wave13.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": dir})

	created := post(t, token, srv.URL+"/api/v1/actors", map[string]any{
		"id": "clerk-1", "name": "Clerk", "authorities": []string{"clerk"},
	})
	if created["id"] != "clerk-1" {
		t.Fatalf("actor=%#v", created)
	}
	actors := get(t, token, srv.URL+"/api/v1/actors")
	if actors == nil {
		t.Fatal("actors list empty")
	}

	issued := post(t, token, srv.URL+"/api/v1/tokens", map[string]any{
		"actor_id": "clerk-1", "name": "review-bot", "scopes": []string{"decide"},
	})
	raw, _ := issued["token"].(string)
	if raw == "" {
		t.Fatalf("token missing: %#v", issued)
	}
	listed := get(t, token, srv.URL+"/api/v1/tokens?actor_id=clerk-1")
	if listed == nil {
		t.Fatal("tokens list empty")
	}

	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk", "expert"}}); err != nil {
		t.Fatal(err)
	}
	domainID := "catalog-cleanup"

	admitted := post(t, token, srv.URL+"/api/admit", map[string]any{
		"domain_id": domainID, "item_id": "queue-1", "auto_advance": false,
		"evidence": []map[string]any{
			{"name": "barcode", "status": "present", "value": "123", "source": "scanner", "sensitivity": "internal"},
			{"name": "title", "status": "present", "value": "oat milk", "source": "feed", "sensitivity": "internal"},
		},
	})
	caseID := admitted["id"].(string)
	proposed := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": caseID})
	_ = postAny(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": proposed["id"]})

	queue := get(t, token, srv.URL+"/api/v1/review/queue")
	if queue == nil {
		t.Fatal("queue missing")
	}
	claimed := post(t, token, srv.URL+"/api/cases/"+caseID+"/claim", map[string]any{})
	if claimed["claimed_by"] != "owner-1" {
		t.Fatalf("claim=%#v", claimed)
	}
	_ = post(t, token, srv.URL+"/api/cases/"+caseID+"/claim/renew", map[string]any{})
	_ = post(t, token, srv.URL+"/api/review/tick", map[string]any{})
	cal := get(t, token, srv.URL+"/api/review/calibration")
	if cal == nil {
		t.Fatal("calibration missing")
	}
	_ = post(t, token, srv.URL+"/api/cases/"+caseID+"/claim/release", map[string]any{})

	perm := post(t, token, srv.URL+"/api/v1/standing-permissions", map[string]any{
		"domain_id": domainID, "case_kind": "cluster", "action": "decide",
		"configuration_min": 1, "configuration_max": 10, "max_amount": 0, "error_limit": 0.2,
		"ends_at": "2027-01-01T00:00:00Z",
	})
	permID, _ := perm["id"].(string)
	if permID == "" {
		t.Fatalf("standing=%#v", perm)
	}
	budget := get(t, token, srv.URL+"/api/v1/standing-permissions/"+permID+"/budget")
	if budget == nil {
		t.Fatal("budget missing")
	}

	req, err := http.NewRequest(http.MethodDelete, srv.URL+"/api/v1/tokens/"+issued["id"].(string), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("revoke status=%d", resp.StatusCode)
	}

	code, _ := postStatus(t, "", srv.URL+"/api/v1/actors", map[string]any{"id": "x"})
	if code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated actors -> %d", code)
	}
}

func TestOIDCStatusIsPublicAndOmitsSecrets(t *testing.T) {
	_, srv, _ := startAPI(t, "oidc-status.db")
	resp, err := http.Get(srv.URL + "/api/auth/oidc")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("oidc status %d", resp.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["enabled"]; !ok {
		t.Fatalf("missing enabled: %#v", body)
	}
	if _, leaked := body["client_secret"]; leaked {
		t.Fatal("OIDC status leaked a secret")
	}
}

func TestOIDCLoginWithMockDiscoveryAndJWKS(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var nonce string
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 "http://" + r.Host,
				"authorization_endpoint": "http://" + r.Host + "/authorize",
				"token_endpoint":         "http://" + r.Host + "/token",
				"jwks_uri":               "http://" + r.Host + "/jwks",
			})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
				"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
			}}})
		case "/token":
			_ = r.ParseForm()
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			idToken := signAPIJWT(t, key, map[string]any{
				"iss": "http://" + r.Host, "sub": "sso-1", "aud": "factory-client",
				"exp": now.Add(time.Hour).Unix(), "nonce": nonce, "email": "sso@example",
				"name": "SSO User", "groups": []string{"reviewers"},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"id_token": idToken, "token_type": "Bearer"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer idp.Close()

	t.Setenv("AGENT_FACTORY_OIDC_ISSUER", idp.URL)
	t.Setenv("AGENT_FACTORY_OIDC_CLIENT_ID", "factory-client")
	t.Setenv("AGENT_FACTORY_OIDC_CLIENT_SECRET", "secret")
	t.Setenv("AGENT_FACTORY_OIDC_REDIRECT_URL", "http://127.0.0.1/api/auth/oidc/callback")
	t.Setenv("AGENT_FACTORY_OIDC_AUTHORITY_MAP", `{"reviewers":"expert"}`)
	t.Setenv("AGENT_FACTORY_EGRESS_ALLOWLIST", "127.0.0.1,localhost")

	f, srv, _ := startAPI(t, "oidc.db")
	f.EgressAllowlist = []string{"127.0.0.1", "localhost"}

	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Get(srv.URL + "/api/auth/oidc/login")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("login status=%d", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	parsed, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	state := parsed.Query().Get("state")
	nonce = parsed.Query().Get("nonce")
	if state == "" || nonce == "" {
		t.Fatalf("redirect=%s", loc)
	}
	var stateCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "agent_factory_oidc_state" && c.Value != "" {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("missing OIDC state cookie")
	}
	cbReq, err := http.NewRequest(http.MethodGet, srv.URL+"/api/auth/oidc/callback?code=abc&state="+url.QueryEscape(state), nil)
	if err != nil {
		t.Fatal(err)
	}
	cbReq.AddCookie(stateCookie)
	cb, err := client.Do(cbReq)
	if err != nil {
		t.Fatal(err)
	}
	defer cb.Body.Close()
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("callback status=%d", cb.StatusCode)
	}
	if loc := cb.Header.Get("Location"); loc != "/" {
		t.Fatalf("callback redirect=%s", loc)
	}
	found := false
	for _, c := range cb.Cookies() {
		if c.Name == "agent_factory_session" && c.Value != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing session cookie")
	}
	meReq, err := http.NewRequest(http.MethodGet, srv.URL+"/api/auth/me", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cb.Cookies() {
		meReq.AddCookie(c)
	}
	meResp, err := http.DefaultClient.Do(meReq)
	if err != nil {
		t.Fatal(err)
	}
	defer meResp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(meResp.Body).Decode(&body)
	if body["id"] != "oidc-sso-1" {
		t.Fatalf("principal=%#v", body)
	}
	if !strings.Contains(fmtAuthorities(body["authorities"]), "expert") {
		t.Fatalf("authorities=%#v", body["authorities"])
	}
}

func signAPIJWT(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"})
	payload, _ := json.Marshal(claims)
	enc := base64.RawURLEncoding.EncodeToString
	signing := enc(header) + "." + enc(payload)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return signing + "." + enc(sig)
}

func fmtAuthorities(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
