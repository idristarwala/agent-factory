package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

// OIDCConfig is optional browser SSO mapped onto domain authorities.
type OIDCConfig struct {
	Issuer         string
	ClientID       string
	ClientSecret   string
	RedirectURL    string
	AuthorityClaim string
	AuthorityMap   map[string]string
}

func LoadOIDCConfig() OIDCConfig {
	cfg := OIDCConfig{
		Issuer:         strings.TrimSpace(os.Getenv("AGENT_FACTORY_OIDC_ISSUER")),
		ClientID:       strings.TrimSpace(os.Getenv("AGENT_FACTORY_OIDC_CLIENT_ID")),
		ClientSecret:   strings.TrimSpace(os.Getenv("AGENT_FACTORY_OIDC_CLIENT_SECRET")),
		RedirectURL:    strings.TrimSpace(os.Getenv("AGENT_FACTORY_OIDC_REDIRECT_URL")),
		AuthorityClaim: strings.TrimSpace(os.Getenv("AGENT_FACTORY_OIDC_AUTHORITY_CLAIM")),
	}
	if cfg.AuthorityClaim == "" {
		cfg.AuthorityClaim = "groups"
	}
	if raw := strings.TrimSpace(os.Getenv("AGENT_FACTORY_OIDC_AUTHORITY_MAP")); raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg.AuthorityMap)
	}
	return cfg
}

func (c OIDCConfig) Enabled() bool {
	return c.Issuer != "" && c.ClientID != "" && c.RedirectURL != ""
}

type oidcDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

func (f *Factory) StartOIDCLogin() (string, error) {
	cfg := LoadOIDCConfig()
	if !cfg.Enabled() {
		return "", f.refuse("oidc", "OIDC login is not configured")
	}
	disc, err := f.fetchOIDCDiscovery(cfg)
	if err != nil {
		return "", err
	}
	state := ids.New("oidc")
	nonce, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	verifier, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	expires := clock.Format(f.Clock.Now().Add(10 * time.Minute).UTC())
	if err := f.Store.PutOIDCState(state, nonce, verifier, f.Clock.NowISO(), expires); err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", cfg.RedirectURL)
	q.Set("scope", "openid profile email")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", auth.PKCEChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	return disc.AuthorizationEndpoint + "?" + q.Encode(), nil
}

func (f *Factory) FinishOIDCLogin(code, state string) (model.Person, string, error) {
	cfg := LoadOIDCConfig()
	if !cfg.Enabled() {
		return model.Person{}, "", f.refuse("oidc", "OIDC login is not configured")
	}
	nonce, verifier, expires, err := f.Store.TakeOIDCState(state)
	if err != nil {
		return model.Person{}, "", err
	}
	if nonce == "" {
		return model.Person{}, "", f.refuse("oidc", "unknown or reused OIDC state")
	}
	if expires != "" && clock.After(f.Clock.NowISO(), expires) {
		return model.Person{}, "", f.refuse("oidc", "OIDC state expired")
	}
	disc, err := f.fetchOIDCDiscovery(cfg)
	if err != nil {
		return model.Person{}, "", err
	}
	idToken, err := f.exchangeOIDCCode(cfg, disc, code, verifier)
	if err != nil {
		return model.Person{}, "", err
	}
	keys, err := f.fetchJWKS(disc.JWKSURI)
	if err != nil {
		return model.Person{}, "", err
	}
	claims, err := auth.ParseAndVerifyIDToken(idToken, keys, disc.Issuer, cfg.ClientID, nonce, f.Clock.Now())
	if err != nil {
		return model.Person{}, "", f.refuse("oidc", err.Error())
	}
	person := f.personFromOIDC(cfg, claims)
	if err := f.RegisterPerson(person); err != nil {
		return model.Person{}, "", err
	}
	cookie, err := f.CreateSession(person.ID)
	return person, cookie, err
}

func (f *Factory) personFromOIDC(cfg OIDCConfig, claims auth.IDTokenClaims) model.Person {
	id := "oidc-" + claims.Subject
	if existing := f.findOIDCPerson(claims.Subject); existing.ID != "" {
		id = existing.ID
	}
	name := first(claims.Name, first(claims.Email, claims.Subject))
	authorities := mapOIDCAuthorities(cfg, claims)
	if len(authorities) == 0 {
		authorities = []string{"clerk"}
	}
	return model.Person{ID: id, Name: name, Authorities: authorities, Email: claims.Email, OIDCSubject: claims.Subject}
}

func (f *Factory) findOIDCPerson(subject string) model.Person {
	for _, p := range f.allPeople() {
		if p.OIDCSubject == subject {
			return p
		}
	}
	return model.Person{}
}

func mapOIDCAuthorities(cfg OIDCConfig, claims auth.IDTokenClaims) []string {
	values := claims.Groups
	if cfg.AuthorityClaim != "" && cfg.AuthorityClaim != "groups" && claims.Raw != nil {
		values = append(values, stringClaimValues(claims.Raw[cfg.AuthorityClaim])...)
	}
	if claims.Raw != nil {
		values = append(values, stringClaimValues(claims.Raw[cfg.AuthorityClaim])...)
	}
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		mapped := value
		if cfg.AuthorityMap != nil {
			if role, ok := cfg.AuthorityMap[value]; ok {
				mapped = role
			} else {
				continue
			}
		}
		if mapped == "" || seen[mapped] {
			continue
		}
		seen[mapped] = true
		out = append(out, mapped)
	}
	return out
}

func stringClaimValues(v any) []string {
	switch t := v.(type) {
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	case []any:
		var out []string
		for _, item := range t {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return t
	default:
		return nil
	}
}

func (f *Factory) fetchOIDCDiscovery(cfg OIDCConfig) (oidcDiscovery, error) {
	var disc oidcDiscovery
	issuer := strings.TrimRight(cfg.Issuer, "/")
	if err := f.getJSON(issuer+"/.well-known/openid-configuration", &disc); err != nil {
		return disc, err
	}
	if disc.Issuer == "" {
		disc.Issuer = issuer
	}
	return disc, nil
}

func (f *Factory) fetchJWKS(uri string) (auth.JWKS, error) {
	var keys auth.JWKS
	err := f.getJSON(uri, &keys)
	return keys, err
}

func (f *Factory) exchangeOIDCCode(cfg OIDCConfig, disc oidcDiscovery, code, verifier string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", cfg.RedirectURL)
	form.Set("client_id", cfg.ClientID)
	form.Set("code_verifier", verifier)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	req, err := http.NewRequest(http.MethodPost, disc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.EgressPolicy().Client(15 * time.Second).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return "", f.refuse("oidc", "token endpoint refused the authorization code")
	}
	var body struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", err
	}
	if body.IDToken == "" {
		return "", f.refuse("oidc", "token endpoint returned no id_token")
	}
	return body.IDToken, nil
}

func (f *Factory) getJSON(rawURL string, dest any) error {
	resp, err := f.EgressPolicy().Client(15 * time.Second).Get(rawURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("oidc fetch %s returned %d", rawURL, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(dest)
}
