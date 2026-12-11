// Package auth implements the installed-application OAuth flows observed in
// Antigravity CLI 1.5.28. Access and refresh tokens are only persisted encrypted.
package auth

import (
	"crypto/rand"
	"crypto/tls"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	ConsumerClientID  = "1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com"
	UnifiedClientID   = "884354919052-36trc1jjb3tguiac32ov6cod268c5blh.apps.googleusercontent.com"
	AuthorizationURL  = "https://accounts.google.com/o/oauth2/auth"
	TokenURL          = "https://oauth2.googleapis.com/token"
	UserInfoURL       = "https://www.googleapis.com/oauth2/v2/userinfo"
	HostedRedirectURL = "https://antigravity.google/oauth-callback"
	FlexibleAPIScope  = "https://www.googleapis.com/auth/flexible-api"
)

var businessScopes = []string{
	"https://www.googleapis.com/auth/cloud-platform",
	"https://www.googleapis.com/auth/userinfo.email",
	"https://www.googleapis.com/auth/userinfo.profile",
	"https://www.googleapis.com/auth/cclog",
	"https://www.googleapis.com/auth/experimentsandconfigs",
}

// BusinessScopes and ConsumerScopes return independent copies in native order.
func BusinessScopes() []string { return append([]string(nil), businessScopes...) }
func ConsumerScopes() []string {
	return append(BusinessScopes(), "https://www.googleapis.com/auth/aicode")
}
func ConsumerLoginScopes() []string { return append(ConsumerScopes(), "openid") }

// Options allows endpoint and installed-client overrides for controlled tests
// and separately registered OAuth clients. Empty fields use native defaults.
type Options struct {
	HTTPClient           *http.Client
	AuthorizationURL     string
	TokenURL             string
	UserInfoURL          string
	HostedRedirectURL    string
	ConsumerClientID     string
	ConsumerClientSecret string
	UnifiedClientID      string
	UnifiedClientSecret  string
	Now                  func() time.Time
	Random               io.Reader
	RefreshTimeout       time.Duration
	LoginTimeout         time.Duration
}

func (o Options) defaults() Options {
	if o.HTTPClient == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.MaxIdleConnsPerHost = 100
		tr.ResponseHeaderTimeout = 0
		tr.ForceAttemptHTTP2 = false
		tr.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
		tr.Protocols = new(http.Protocols)
		tr.Protocols.SetHTTP1(true)
		if tr.TLSClientConfig != nil {
			tr.TLSClientConfig = tr.TLSClientConfig.Clone()
			protos := make([]string, 0, len(tr.TLSClientConfig.NextProtos))
			for _, proto := range tr.TLSClientConfig.NextProtos {
				if !strings.EqualFold(proto, "h2") {
					protos = append(protos, proto)
				}
			}
			tr.TLSClientConfig.NextProtos = protos
		}
		// Native OAuth requests use the Cloud Code transport without a client
		// timeout. Base refresh and named scopes apply their own deadline rules.
		o.HTTPClient = &http.Client{Transport: tr}
	}
	if o.AuthorizationURL == "" {
		o.AuthorizationURL = AuthorizationURL
	}
	if o.TokenURL == "" {
		o.TokenURL = TokenURL
	}
	if o.UserInfoURL == "" {
		o.UserInfoURL = UserInfoURL
	}
	if o.HostedRedirectURL == "" {
		o.HostedRedirectURL = HostedRedirectURL
	}
	if o.ConsumerClientID == "" {
		o.ConsumerClientID = ConsumerClientID
	}
	if o.ConsumerClientSecret == "" {
		o.ConsumerClientSecret = nativeConsumerSecret
	}
	if o.UnifiedClientID == "" {
		o.UnifiedClientID = UnifiedClientID
	}
	if o.UnifiedClientSecret == "" {
		o.UnifiedClientSecret = nativeUnifiedSecret
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Random == nil {
		o.Random = rand.Reader
	}
	if o.RefreshTimeout <= 0 {
		o.RefreshTimeout = 30 * time.Second
	}
	if o.LoginTimeout <= 0 {
		o.LoginTimeout = 10 * time.Minute
	}
	return o
}

func (o Options) client(unified bool) (string, string) {
	if unified {
		return o.UnifiedClientID, o.UnifiedClientSecret
	}
	return o.ConsumerClientID, o.ConsumerClientSecret
}
