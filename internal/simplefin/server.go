package simplefin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/drewdev02/enzona-simplefin/internal/enzona"
	"github.com/drewdev02/enzona-simplefin/internal/store"
)

const enzonaConnID = "CON-ENZONA"

// Server exposes the SimpleFIN v1/v2 HTTP protocol backed by EnZona and the local store.
type Server struct {
	Store     *store.Store
	Enzona    EnzonaAPI
	PublicURL string
	SyncTTL   time.Duration

	syncMu   sync.Mutex
	lastErrs []SyncError
}

// Handler returns an http.Handler serving /claim/{id}, /info, and /accounts.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/info", s.handleInfo)
	mux.HandleFunc("/accounts", s.handleAccounts)
	mux.HandleFunc("/claim/", s.handleClaim)
	return mux
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, InfoResponse{
		Versions: []string{"1.0", "2.0"},
	})
}

func (s *Server) handleClaim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tokenID := strings.TrimPrefix(r.URL.Path, "/claim/")
	tokenID = strings.Trim(tokenID, "/")
	if tokenID == "" || strings.Contains(tokenID, "/") {
		http.Error(w, "invalid setup token", http.StatusForbidden)
		return
	}

	client, password, err := s.Store.ClaimSetupToken(tokenID)
	if err != nil {
		http.Error(w, "setup token not found or already claimed", http.StatusForbidden)
		return
	}

	baseURL := s.resolvePublicURL(r)
	parsed, err := url.Parse(baseURL)
	if err != nil {
		http.Error(w, "server public URL misconfigured", http.StatusInternalServerError)
		return
	}
	parsed.User = url.UserPassword(client.Username, password)
	accessURL := strings.TrimRight(parsed.String(), "/")

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(accessURL))
}

func (s *Server) handleAccounts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	username, password, ok := r.BasicAuth()
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="SimpleFIN"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if _, valid := s.Store.AuthenticateBasic(username, password); !valid {
		http.Error(w, "invalid access credentials", http.StatusForbidden)
		return
	}

	q := r.URL.Query()
	var startDate *int64
	if raw := q.Get("start-date"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			http.Error(w, "invalid start-date", http.StatusBadRequest)
			return
		}
		startDate = &v
	}
	var endDate *int64
	if raw := q.Get("end-date"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			http.Error(w, "invalid end-date", http.StatusBadRequest)
			return
		}
		endDate = &v
	}

	balancesOnly := q.Get("balances-only") == "1" || strings.EqualFold(q.Get("balances-only"), "true")
	accountFilter := make(map[string]struct{})
	for _, id := range q["account"] {
		if id != "" {
			accountFilter[id] = struct{}{}
		}
	}

	syncErrs := s.ensureFreshSync(r.Context())
	stored := s.Store.ListAccounts()
	baseURL := s.resolvePublicURL(r)

	isV2 := strings.HasPrefix(q.Get("version"), "2")
	if isV2 {
		resp := buildV2Response(stored, syncErrs, baseURL, balancesOnly, startDate, endDate, accountFilter)
		writeJSON(w, http.StatusOK, resp)
		return
	}

	resp := buildV1Response(stored, syncErrs, baseURL, balancesOnly, startDate, endDate, accountFilter)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) ensureFreshSync(ctx context.Context) []SyncError {
	if s.Enzona == nil {
		return nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	ttl := s.SyncTTL
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	lastSync := s.Store.LastSyncAt()
	hasAccounts := len(s.Store.ListAccounts()) > 0
	if hasAccounts && lastSync > 0 && time.Since(time.Unix(lastSync, 0)) < ttl {
		return append([]SyncError(nil), s.lastErrs...)
	}

	errs := SyncAll(ctx, s.Enzona, s.Store)
	s.lastErrs = errs
	return append([]SyncError(nil), errs...)
}

func (s *Server) resolvePublicURL(r *http.Request) string {
	if s.PublicURL != "" {
		return strings.TrimRight(s.PublicURL, "/")
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "127.0.0.1:8080"
	}
	return scheme + "://" + host
}

func buildV1Response(
	stored []store.StoredAccount,
	syncErrs []SyncError,
	sfinURL string,
	balancesOnly bool,
	startDate, endDate *int64,
	accountFilter map[string]struct{},
) AccountSetV1 {
	errs := make([]string, 0, len(syncErrs))
	for _, e := range syncErrs {
		errs = append(errs, e.Message)
	}
	accounts := make([]Account, 0, len(stored))
	for _, sa := range stored {
		if len(accountFilter) > 0 {
			if _, ok := accountFilter[sa.ID]; !ok {
				continue
			}
		}
		orgName := sa.BankName
		if orgName == "" {
			orgName = "EnZona"
		}
		acc := mapStoredAccount(sa, balancesOnly, startDate, endDate)
		acc.Org = &Organization{
			Domain:  "enzona.net",
			SfinURL: sfinURL,
			Name:    orgName,
			URL:     "https://www.enzona.net",
			ID:      "enzona-" + sa.BankCode,
		}
		accounts = append(accounts, acc)
	}
	return AccountSetV1{
		Errors:   errs,
		Accounts: accounts,
	}
}

func buildV2Response(
	stored []store.StoredAccount,
	syncErrs []SyncError,
	sfinURL string,
	balancesOnly bool,
	startDate, endDate *int64,
	accountFilter map[string]struct{},
) AccountSetV2 {
	errlist := make([]ErrItem, 0, len(syncErrs))
	for _, e := range syncErrs {
		errlist = append(errlist, ErrItem{
			Code:    e.Code,
			Message: e.Message,
			ConnID:  enzonaConnID,
			Account: e.Account,
		})
	}

	accounts := make([]Account, 0, len(stored))
	for _, sa := range stored {
		if len(accountFilter) > 0 {
			if _, ok := accountFilter[sa.ID]; !ok {
				continue
			}
		}
		acc := mapStoredAccount(sa, balancesOnly, startDate, endDate)
		acc.ConnID = enzonaConnID
		accounts = append(accounts, acc)
	}

	conns := []Connection{}
	if len(accounts) > 0 {
		conns = append(conns, Connection{
			ConnID:  enzonaConnID,
			Name:    "EnZona",
			OrgID:   "enzona.net",
			OrgURL:  "https://www.enzona.net",
			SfinURL: sfinURL,
		})
	}

	return AccountSetV2{
		ErrList:     errlist,
		Connections: conns,
		Accounts:    accounts,
	}
}

func mapStoredAccount(
	sa store.StoredAccount,
	balancesOnly bool,
	startDate, endDate *int64,
) Account {
	bal := "0.00"
	if sa.BalanceMinor != nil {
		bal = enzona.FormatMinorUnits(*sa.BalanceMinor)
	}
	avail := ""
	if sa.AvailableMinor != nil {
		avail = enzona.FormatMinorUnits(*sa.AvailableMinor)
	}
	acc := Account{
		ID:               sa.ID,
		Name:             sa.Name,
		Currency:         sa.Currency,
		Balance:          bal,
		AvailableBalance: avail,
		BalanceDate:      sa.BalanceDate,
	}

	if !balancesOnly {
		txs := make([]Transaction, 0, len(sa.Transactions))
		for _, stx := range sa.Transactions {
			if startDate != nil && stx.Posted < *startDate {
				continue
			}
			if endDate != nil && stx.Posted >= *endDate {
				continue
			}
			txs = append(txs, Transaction{
				ID:          stx.ID,
				Posted:      stx.Posted,
				Amount:      enzona.FormatMinorUnits(stx.AmountMinor),
				Description: stx.Description,
				Payee:       stx.Payee,
				Memo:        stx.Memo,
			})
		}
		sort.Slice(txs, func(i, j int) bool {
			if txs[i].Posted != txs[j].Posted {
				return txs[i].Posted > txs[j].Posted
			}
			return txs[i].ID < txs[j].ID
		})
		acc.Transactions = txs
	}
	return acc
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
}
