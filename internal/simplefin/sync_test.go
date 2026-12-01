package simplefin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/drewdev02/enzona-simplefin/internal/enzona"
	"github.com/drewdev02/enzona-simplefin/internal/store"
)

type stubEnzona struct {
	cards      []enzona.BankCard
	activities map[string]enzona.CardActivity
	failCards  map[string]error
}

func (s *stubEnzona) GetCards(_ context.Context, _ string) ([]enzona.BankCard, error) {
	return s.cards, nil
}

func (s *stubEnzona) GetCardActivity(_ context.Context, id string) (enzona.CardActivity, error) {
	if err, ok := s.failCards[id]; ok {
		return enzona.CardActivity{}, err
	}
	return s.activities[id], nil
}

func TestSyncAllDeterministicIDsAndPartialErrors(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := st.SaveTokens(enzona.TokenSet{
		AccessToken: "tok",
		IDToken:     makeSyncTestJWT("andrew"),
	}); err != nil {
		t.Fatalf("SaveTokens: %v", err)
	}

	bal := int64(90000)
	day := time.Date(2026, 10, 14, 17, 0, 0, 0, time.UTC)
	api := &stubEnzona{
		cards: []enzona.BankCard{
			{ID: "card-ok", Last4: "1234", BankName: "BANDEC", Currency: "CUP", IsPrimary: true},
			{ID: "card-fail", Last4: "5678", BankName: "BPA", Currency: "USD"},
		},
		activities: map[string]enzona.CardActivity{
			"card-ok": {
				BalanceMinor: &bal,
				Currency:     "CUP",
				Operations: []enzona.CardOperation{
					{Kind: enzona.KindMobileTopup, Direction: enzona.DirectionDebit, AmountMinor: 32400, RawDesc: "RECA", RawChannel: "ATM", DateText: "14/10/26", PostedAt: day},
					{Kind: enzona.KindMobileTopup, Direction: enzona.DirectionDebit, AmountMinor: 32400, RawDesc: "RECA", RawChannel: "ATM", DateText: "14/10/26", PostedAt: day},
				},
			},
		},
		failCards: map[string]error{
			"card-fail": errors.New("transient 500"),
		},
	}

	errs := SyncAll(context.Background(), api, st)
	if len(errs) != 1 || errs[0].Account != "card-fail" {
		t.Fatalf("unexpected sync errs: %+v", errs)
	}

	// Sync a second time with the same snapshot: transaction count must stay 2 (no duplicates).
	errs2 := SyncAll(context.Background(), api, st)
	if len(errs2) != 1 {
		t.Fatalf("expected 1 error on second sync, got %+v", errs2)
	}

	accs := st.ListAccounts()
	if len(accs) != 1 || len(accs[0].Transactions) != 2 {
		t.Fatalf("expected 1 account with 2 deduplicated txs, got %+v", accs)
	}
}

func makeSyncTestJWT(sub string) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	plBytes, _ := json.Marshal(map[string]any{"sub": sub})
	pl := base64.RawURLEncoding.EncodeToString(plBytes)
	return hdr + "." + pl + ".sig"
}
