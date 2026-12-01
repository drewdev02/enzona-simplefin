package simplefin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/drewdev02/enzona-simplefin/internal/enzona"
	"github.com/drewdev02/enzona-simplefin/internal/store"
)

type fakeEnzona struct {
	cards      []enzona.BankCard
	activities map[string]enzona.CardActivity
	failCards  map[string]error
}

func (f *fakeEnzona) GetCards(_ context.Context, _ string) ([]enzona.BankCard, error) {
	return f.cards, nil
}

func (f *fakeEnzona) GetCardActivity(_ context.Context, id string) (enzona.CardActivity, error) {
	if err, ok := f.failCards[id]; ok {
		return enzona.CardActivity{}, err
	}
	return f.activities[id], nil
}

func TestSimpleFINClaimAndAccountsV1V2(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.SaveTokens(enzona.TokenSet{
		AccessToken: "tok",
		IDToken:     makeJWT("andrew"),
	}); err != nil {
		t.Fatalf("SaveTokens: %v", err)
	}

	bal1 := int64(156515)
	avail1 := int64(150000)
	day1 := time.Date(2026, 10, 14, 17, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 10, 15, 17, 0, 0, 0, time.UTC)

	api := &fakeEnzona{
		cards: []enzona.BankCard{
			{ID: "card-cup", Last4: "5800", BankName: "BANDEC", BankCode: "06", Currency: "CUP", IsPrimary: true},
			{ID: "card-err", Last4: "9999", BankName: "BPA", BankCode: "03", Currency: "USD"},
		},
		activities: map[string]enzona.CardActivity{
			"card-cup": {
				BalanceMinor:   &bal1,
				AvailableMinor: &avail1,
				Currency:       "CUP",
				Operations: []enzona.CardOperation{
					// Duplicate same-day identical operations must receive distinct deterministic IDs.
					{Kind: enzona.KindMobileTopup, Direction: enzona.DirectionDebit, AmountMinor: 32400, RawDesc: "RECA", RawChannel: "ATM", DateText: "14/10/26", PostedAt: day1},
					{Kind: enzona.KindMobileTopup, Direction: enzona.DirectionDebit, AmountMinor: 32400, RawDesc: "RECA", RawChannel: "ATM", DateText: "14/10/26", PostedAt: day1},
					{Kind: enzona.KindMerchantPayment, Direction: enzona.DirectionDebit, AmountMinor: 5000, MerchantAlias: "Cafeteria", RawChannel: "ENZ", DateText: "15/10/26", PostedAt: day2},
				},
			},
		},
		failCards: map[string]error{
			"card-err": errors.New("enzona HTTP 500"),
		},
	}

	srv := &Server{
		Store:   st,
		Enzona:  api,
		SyncTTL: time.Minute,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	srv.PublicURL = ts.URL

	// 1. Setup Token -> Claim -> Access URL
	setupTok, err := st.CreateSetupToken("Actual Budget")
	if err != nil {
		t.Fatalf("CreateSetupToken: %v", err)
	}
	resp, err := http.Post(ts.URL+"/claim/"+setupTok.ID, "text/plain", nil)
	if err != nil {
		t.Fatalf("POST /claim: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("claim status=%d body=%s", resp.StatusCode, body)
	}
	accessURL := string(body)

	// One-time setup token must reject a second claim.
	resp2, err := http.Post(ts.URL+"/claim/"+setupTok.ID, "text/plain", nil)
	if err != nil {
		t.Fatalf("second POST /claim: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("second claim status=%d, want 403", resp2.StatusCode)
	}

	// 2. GET /info
	infoResp, err := http.Get(ts.URL + "/info")
	if err != nil {
		t.Fatalf("GET /info: %v", err)
	}
	var info InfoResponse
	_ = json.NewDecoder(infoResp.Body).Decode(&info)
	infoResp.Body.Close()
	if len(info.Versions) < 2 {
		t.Fatalf("unexpected /info versions: %+v", info.Versions)
	}

	// 3. Unauthenticated GET /accounts -> 401
	unauthResp, err := http.Get(ts.URL + "/accounts")
	if err != nil {
		t.Fatalf("unauth GET /accounts: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d, want 401", unauthResp.StatusCode)
	}

	// 4. Authenticated v1 GET /accounts
	parsedAccess, err := url.Parse(accessURL)
	if err != nil {
		t.Fatalf("parse accessURL: %v", err)
	}
	user := parsedAccess.User.Username()
	pass, _ := parsedAccess.User.Password()
	cleanBase := "http://" + parsedAccess.Host

	v1 := fetchJSON[AccountSetV1](t, cleanBase+"/accounts", user, pass)
	if len(v1.Errors) != 1 {
		t.Fatalf("expected 1 partial error for card-err, got %+v", v1.Errors)
	}
	if len(v1.Accounts) != 1 || v1.Accounts[0].Balance != "1565.15" {
		t.Fatalf("unexpected v1 accounts: %+v", v1.Accounts)
	}
	if len(v1.Accounts[0].Transactions) != 3 {
		t.Fatalf("expected 3 deduplicated transactions, got %d", len(v1.Accounts[0].Transactions))
	}
	if v1.Accounts[0].Transactions[0].Amount != "-50.00" || v1.Accounts[0].Transactions[0].Payee != "Cafeteria" {
		t.Fatalf("unexpected newest tx: %+v", v1.Accounts[0].Transactions[0])
	}

	// 5. v2 + start-date filter + balances-only
	v2 := fetchJSON[AccountSetV2](t, cleanBase+"/accounts?version=2&start-date="+strconv.FormatInt(day2.Unix(), 10), user, pass)
	if len(v2.ErrList) != 1 || v2.ErrList[0].Account != "card-err" {
		t.Fatalf("unexpected v2 errlist: %+v", v2.ErrList)
	}
	if len(v2.Connections) != 1 || len(v2.Accounts[0].Transactions) != 1 {
		t.Fatalf("unexpected v2 response: %+v", v2)
	}

	balOnly := fetchJSON[AccountSetV2](t, cleanBase+"/accounts?version=2&balances-only=1", user, pass)
	if len(balOnly.Accounts[0].Transactions) != 0 {
		t.Fatalf("expected 0 transactions with balances-only=1, got %d", len(balOnly.Accounts[0].Transactions))
	}
}

func fetchJSON[T any](t *testing.T, targetURL, user, pass string) T {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.SetBasicAuth(user, pass)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do(%s): %v", targetURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status=%d", targetURL, resp.StatusCode)
	}
	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s: %v", targetURL, err)
	}
	return out
}

func makeJWT(sub string) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	plBytes, _ := json.Marshal(map[string]any{"sub": sub})
	pl := base64.RawURLEncoding.EncodeToString(plBytes)
	return hdr + "." + pl + ".sig"
}
