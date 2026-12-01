package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/drewdev02/enzona-simplefin/internal/enzona"
)

func TestStorePersistencePermissionsAndAuth(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "nested", "state.json")
	st, err := Open(statePath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if err := st.SaveTokens(enzona.TokenSet{
		AccessToken:  "access-1",
		RefreshToken: "refresh-1",
		IDToken:      "id-1",
	}); err != nil {
		t.Fatalf("SaveTokens: %v", err)
	}

	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("state file mode=%o, want 0600", mode)
	}

	setup, err := st.CreateSetupToken("Actual")
	if err != nil {
		t.Fatalf("CreateSetupToken: %v", err)
	}
	client, secret, err := st.ClaimSetupToken(setup.ID)
	if err != nil {
		t.Fatalf("ClaimSetupToken: %v", err)
	}
	if _, _, err := st.ClaimSetupToken(setup.ID); err != ErrNotFound {
		t.Fatalf("second claim err=%v, want ErrNotFound", err)
	}

	// Reopen from disk and confirm hashed credentials + tokens survive.
	reopened, err := Open(statePath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	toks, ok := reopened.GetTokens()
	if !ok || toks.RefreshToken != "refresh-1" {
		t.Fatalf("unexpected reopened tokens: %+v ok=%v", toks, ok)
	}
	if _, valid := reopened.AuthenticateBasic(client.Username, "wrong"); valid {
		t.Fatal("AuthenticateBasic accepted wrong secret")
	}
	if _, valid := reopened.AuthenticateBasic(client.Username, secret); !valid {
		t.Fatal("AuthenticateBasic rejected valid secret")
	}
	if err := reopened.RevokeClient(client.Username); err != nil {
		t.Fatalf("RevokeClient: %v", err)
	}
	if _, valid := reopened.AuthenticateBasic(client.Username, secret); valid {
		t.Fatal("revoked client still authenticated")
	}
}

func TestUpsertAccountSnapshotMergesHistory(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	bal1 := int64(50000)
	if err := st.UpsertAccountSnapshot(
		StoredAccount{ID: "c1", Name: "Card 1", Currency: "CUP", BalanceMinor: &bal1},
		[]StoredTransaction{{ID: "tx-old", Posted: 100, AmountMinor: -1000, Description: "Old"}},
	); err != nil {
		t.Fatalf("first upsert: %v", err)
	}

	bal2 := int64(48000)
	if err := st.UpsertAccountSnapshot(
		StoredAccount{ID: "c1", Name: "Card 1", Currency: "CUP", BalanceMinor: &bal2},
		[]StoredTransaction{{ID: "tx-new", Posted: 200, AmountMinor: -2000, Description: "New"}},
	); err != nil {
		t.Fatalf("second upsert: %v", err)
	}

	accs := st.ListAccounts()
	if len(accs) != 1 || len(accs[0].Transactions) != 2 {
		t.Fatalf("expected 1 account with 2 merged txs, got %+v", accs)
	}
}
