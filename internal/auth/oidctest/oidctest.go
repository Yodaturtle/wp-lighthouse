// Package oidctest provides a minimal OpenID provider for tests: discovery, keys and signing.
package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/go-jose/go-jose/v4"
)

// Provider serves discovery and keys and signs tokens with its key.
type Provider struct {
	URL string
	Key *rsa.PrivateKey
	srv *httptest.Server
	// Codes maps an authorization code to the claims of the ID token handed out for it.
	// "iss" is filled in; everything else is the business of the test.
	Codes map[string]map[string]any
	// Secret is the client secret accepted for a token of the client itself. While it is
	// empty the provider answers like one whose client has no service account.
	Secret string
}

// New starts a provider.
func New() *Provider {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	p := &Provider{Key: key, Codes: map[string]map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("grant_type") == "client_credentials" {
			_, secret, basic := r.BasicAuth()
			if !basic {
				secret = r.FormValue("client_secret")
			}
			w.Header().Set("Content-Type", "application/json")
			switch {
			case p.Secret == "":
				w.WriteHeader(http.StatusUnauthorized)
				w.Write([]byte(`{"error":"unauthorized_client","error_description":"Client not enabled to retrieve service account"}`))
			case secret != p.Secret:
				w.WriteHeader(http.StatusUnauthorized)
				w.Write([]byte(`{"error":"invalid_client","error_description":"Invalid client credentials"}`))
			default:
				json.NewEncoder(w).Encode(map[string]any{"access_token": "service", "token_type": "Bearer", "expires_in": 300})
			}
			return
		}
		claims, ok := p.Codes[r.FormValue("code")]
		if !ok {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		claims["iss"] = p.URL
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "opaque", "token_type": "Bearer", "expires_in": 300, "id_token": p.Sign(claims)})
	})
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/auth", "token_endpoint": p.URL + "/token", "end_session_endpoint": p.URL + "/logout", "jwks_uri": p.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	p.srv = httptest.NewServer(mux)
	p.URL = p.srv.URL
	return p
}

// Close stops the provider.
func (p *Provider) Close() { p.srv.Close() }

// Sign returns a token with the given claims, signed by the provider.
func (p *Provider) Sign(claims map[string]any) string { return SignWith(p.Key, claims) }

// SignWith signs with any key, for tokens the provider did not issue.
func SignWith(key *rsa.PrivateKey, claims map[string]any) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "k1"))
	if err != nil {
		panic(err)
	}
	payload, _ := json.Marshal(claims)
	jws, err := signer.Sign(payload)
	if err != nil {
		panic(err)
	}
	out, _ := jws.CompactSerialize()
	return out
}
