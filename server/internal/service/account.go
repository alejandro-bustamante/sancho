package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	"github.com/alejandro-bustamante/sancho/server/internal/redact"
)

const (
	okCacheTTL          = 10 * time.Minute
	unavailableCacheTTL = 30 * time.Second
	maxFieldLen         = 4096
	maxSecrets          = 10
)

var sources = []string{config.SourceQobuz, config.SourceDeezer}

// AccountService reports the state of each source account and changes the
// credentials in use. It never returns or logs credentials or raw HTTP errors
// (request URLs carry the token).
type AccountService struct {
	store  *CredentialStore
	red    *redact.Redactor
	client *http.Client
	// Base URLs, replaceable in tests.
	QobuzBase string
	DeezerURL string
	Now       func() time.Time

	mu    sync.Mutex
	cache map[string]cacheEntry
	putMu sync.Mutex // serializes credential changes
}

type cacheEntry struct {
	acc     model.Account
	expires time.Time
}

func NewAccountService(store *CredentialStore, red *redact.Redactor) *AccountService {
	return &AccountService{
		store:     store,
		red:       red,
		client:    &http.Client{Timeout: 10 * time.Second},
		QobuzBase: "https://www.qobuz.com/api.json/0.2",
		DeezerURL: "https://www.deezer.com/ajax/gw-light.php",
		Now:       time.Now,
		cache:     map[string]cacheEntry{},
	}
}

// Get returns the cached state of source, or checks it again.
func (a *AccountService) Get(ctx context.Context, source string, refresh bool) model.Account {
	if !refresh {
		a.mu.Lock()
		e, ok := a.cache[source]
		a.mu.Unlock()
		if ok && a.Now().Before(e.expires) {
			return e.acc
		}
	}
	acc := a.checkCurrent(ctx, source)
	a.mu.Lock()
	a.storeLocked(source, acc)
	a.mu.Unlock()
	return acc
}

// List returns every source, checked in parallel.
func (a *AccountService) List(ctx context.Context, refresh bool) []model.Account {
	out := make([]model.Account, len(sources))
	var wg sync.WaitGroup
	for i, s := range sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = a.Get(ctx, s, refresh)
		}()
	}
	wg.Wait()
	return out
}

func (a *AccountService) storeLocked(source string, acc model.Account) {
	ttl := okCacheTTL
	if acc.Status == string(apierr.Unavailable) {
		ttl = unavailableCacheTTL
	}
	a.cache[source] = cacheEntry{acc: acc, expires: a.Now().Add(ttl)}
}

func (a *AccountService) invalidate(source string) {
	a.mu.Lock()
	delete(a.cache, source)
	a.mu.Unlock()
}

func (a *AccountService) checkCurrent(ctx context.Context, source string) model.Account {
	var acc model.Account
	if source == config.SourceDeezer {
		d, _ := a.store.Deezer()
		acc = a.checkDeezer(ctx, d)
	} else {
		q, _ := a.store.Qobuz()
		acc = a.checkQobuz(ctx, q)
	}
	acc.CredentialsSource = a.store.Origin(source)
	return acc
}

// CredentialsInput is the body of PUT /accounts/{source}/credentials.
type CredentialsInput struct {
	UserID  string   `json:"user_id"`
	Token   string   `json:"token"`
	AppID   string   `json:"app_id"`
	Secrets []string `json:"secrets"`
	ARL     string   `json:"arl"`
}

func checkField(v string) bool {
	if len(v) > maxFieldLen {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func invalid(msg string) *apierr.Error { return apierr.New(apierr.InvalidRequest, msg) }

// SetCredentials tests the candidate credentials without touching the ones in
// use. Only when the account can download are they saved. The error carries
// the code of the failure (422, or 503 when the service did not answer).
func (a *AccountService) SetCredentials(ctx context.Context, source string, in CredentialsInput) (model.Account, error) {
	a.putMu.Lock()
	defer a.putMu.Unlock()

	var candidate any
	var acc model.Account
	switch source {
	case config.SourceQobuz:
		if in.UserID == "" || in.Token == "" {
			return acc, invalid("user_id y token son obligatorios.")
		}
		if len(in.Secrets) > maxSecrets || !checkField(in.UserID) || !checkField(in.Token) || !checkField(in.AppID) {
			return acc, invalid("Alguno de los valores no es válido.")
		}
		for _, s := range in.Secrets {
			if s == "" || !checkField(s) {
				return acc, invalid("Alguno de los valores no es válido.")
			}
		}
		cur, _ := a.store.Qobuz()
		q := QobuzCreds{UserID: in.UserID, Token: in.Token, AppID: in.AppID, Secrets: in.Secrets}
		if q.AppID == "" {
			q.AppID = cur.AppID
		}
		if len(q.Secrets) == 0 {
			q.Secrets = cur.Secrets
		}
		a.red.Add(q.UserID, q.Token, q.AppID)
		a.red.Add(q.Secrets...)
		acc = a.checkQobuz(ctx, q)
		candidate = &q
	case config.SourceDeezer:
		if in.ARL == "" {
			return acc, invalid("arl es obligatorio.")
		}
		if !checkField(in.ARL) {
			return acc, invalid("Alguno de los valores no es válido.")
		}
		a.red.Add(in.ARL)
		d := DeezerCreds{ARL: in.ARL}
		acc = a.checkDeezer(ctx, d)
		candidate = &d
	default:
		return acc, invalid("Fuente desconocida.")
	}

	if !acc.CanDownload {
		log.Printf("accounts: candidate credentials for %s rejected (%s)", source, acc.Status)
		return acc, accountError(acc)
	}
	if err := a.store.Save(source, candidate); err != nil {
		return acc, apierr.New(apierr.Internal, "No se pudieron guardar las credenciales.")
	}
	acc.CredentialsSource = model.CredsSaved
	a.mu.Lock()
	a.storeLocked(source, acc)
	a.mu.Unlock()
	log.Printf("accounts: credentials for %s saved", source)
	return acc, nil
}

// ClearCredentials deletes the saved credentials of source and returns the
// state of the account with the ones from the environment.
func (a *AccountService) ClearCredentials(ctx context.Context, source string) (model.Account, error) {
	a.putMu.Lock()
	defer a.putMu.Unlock()
	if err := a.store.Delete(source); err != nil {
		return model.Account{}, apierr.New(apierr.Internal, "No se pudieron borrar las credenciales.")
	}
	a.invalidate(source)
	log.Printf("accounts: saved credentials for %s deleted", source)
	return a.Get(ctx, source, true), nil
}

// accountError turns a failed account into the API error that explains it.
func accountError(acc model.Account) *apierr.Error {
	code := apierr.Code(acc.Status)
	e := apierr.New(code, acc.Message)
	switch code {
	case apierr.Unavailable, apierr.NotConfigured:
	default:
		e.Status = http.StatusUnprocessableEntity
	}
	return e
}

func (a *AccountService) newAccount(source, status, plan string, maxQ *int, ends string) model.Account {
	acc := model.Account{Source: source, Status: status, CheckedAt: a.Now().UTC(), MaxQuality: maxQ}
	acc.CanDownload = status == model.AccountOK
	acc.CanSearch = acc.CanDownload
	if plan != "" {
		acc.Plan = &plan
	}
	if ends != "" {
		acc.SubscriptionEndsAt = &ends
	}
	acc.Message = accountMessage(source, status)
	return acc
}

func accountMessage(source, status string) string {
	name := strings.ToUpper(source[:1]) + source[1:]
	switch status {
	case model.AccountOK:
		return "La cuenta de " + name + " puede buscar y descargar."
	case string(apierr.NoSubscription):
		return "La cuenta de " + name + " no tiene una suscripción activa."
	case string(apierr.LoginFailed):
		return "No se pudo iniciar sesión en " + name + ": la clave no es válida o venció."
	case string(apierr.BadAppCredentials):
		return "El app_id de " + name + " no es válido."
	case string(apierr.NotConfigured):
		return "No hay credenciales de " + name + " configuradas."
	default:
		return name + " no respondió bien; no se sabe si la clave sirve. Se reintentará."
	}
}

// get runs a GET request and returns the status and body (up to 1 MiB).
// The error text is never exposed: the URL carries the token.
func (a *AccountService) get(ctx context.Context, u string, header http.Header, cookie *http.Cookie) (int, []byte, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, false
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		log.Printf("accounts: request failed (network error)")
		return 0, nil, false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, false
	}
	return resp.StatusCode, body, true
}

func (a *AccountService) checkQobuz(ctx context.Context, q QobuzCreds) model.Account {
	const src = config.SourceQobuz
	if q.UserID == "" || q.Token == "" || q.AppID == "" {
		return a.newAccount(src, string(apierr.NotConfigured), "", nil, "")
	}
	v := url.Values{"user_id": {q.UserID}, "user_auth_token": {q.Token}, "app_id": {q.AppID}}
	status, body, ok := a.get(ctx, a.QobuzBase+"/user/login?"+v.Encode(), http.Header{"X-App-Id": {q.AppID}}, nil)
	unavailable := a.newAccount(src, string(apierr.Unavailable), "", nil, "")
	if !ok {
		return unavailable
	}
	switch {
	case status == http.StatusUnauthorized:
		return a.newAccount(src, string(apierr.LoginFailed), "", nil, "")
	case status == http.StatusBadRequest:
		return a.newAccount(src, string(apierr.BadAppCredentials), "", nil, "")
	case status != http.StatusOK:
		return unavailable
	}
	var r struct {
		User *struct {
			Credential struct {
				Label       string          `json:"label"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			} `json:"credential"`
			Subscription struct {
				EndDate string `json:"end_date"`
			} `json:"subscription"`
		} `json:"user"`
	}
	if json.Unmarshal(body, &r) != nil || r.User == nil {
		return unavailable
	}
	params := strings.TrimSpace(string(r.User.Credential.Parameters))
	switch params {
	case "", "null", "false", "{}", "[]":
		return a.newAccount(src, string(apierr.NoSubscription), "", nil, "")
	}
	plan := r.User.Credential.Label
	if plan == "" {
		plan = r.User.Credential.Description
	}
	maxQ := 4
	var p map[string]any
	if json.Unmarshal(r.User.Credential.Parameters, &p) == nil {
		if v, ok := p["lossless_streaming"].(bool); ok && !v {
			maxQ = 1
		} else if v, ok := p["hires_streaming"].(bool); ok && !v {
			maxQ = 2
		}
	}
	return a.newAccount(src, model.AccountOK, plan, &maxQ, r.User.Subscription.EndDate)
}

func (a *AccountService) checkDeezer(ctx context.Context, d DeezerCreds) model.Account {
	const src = config.SourceDeezer
	if d.ARL == "" {
		return a.newAccount(src, string(apierr.NotConfigured), "", nil, "")
	}
	u := a.DeezerURL + "?method=deezer.getUserData&input=3&api_version=1.0&api_token="
	status, body, ok := a.get(ctx, u, nil, &http.Cookie{Name: "arl", Value: d.ARL})
	unavailable := a.newAccount(src, string(apierr.Unavailable), "", nil, "")
	if !ok || status != http.StatusOK {
		return unavailable
	}
	var r struct {
		Results struct {
			User *struct {
				ID      any            `json:"USER_ID"`
				Options map[string]any `json:"OPTIONS"`
			} `json:"USER"`
		} `json:"results"`
	}
	if json.Unmarshal(body, &r) != nil || r.Results.User == nil {
		return unavailable
	}
	if id := fmt.Sprint(r.Results.User.ID); id == "" || id == "0" || id == "<nil>" {
		return a.newAccount(src, string(apierr.LoginFailed), "", nil, "")
	}
	o := r.Results.User.Options
	var maxQ int
	var plan string
	switch {
	case o["web_lossless"] == true || o["mobile_lossless"] == true:
		maxQ, plan = 2, "hifi"
	case o["web_hq"] == true || o["mobile_hq"] == true:
		maxQ, plan = 1, "premium"
	default:
		// Free accounts are treated like Qobuz free ones: no downloads.
		return a.newAccount(src, string(apierr.NoSubscription), "free", nil, "")
	}
	return a.newAccount(src, model.AccountOK, plan, &maxQ, "")
}
