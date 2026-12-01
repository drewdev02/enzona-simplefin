package simplefin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/drewdev02/enzona-simplefin/internal/enzona"
	"github.com/drewdev02/enzona-simplefin/internal/store"
)

// EnzonaAPI abstracts the EnZona backend client for sync and testing.
type EnzonaAPI interface {
	GetCards(ctx context.Context, username string) ([]enzona.BankCard, error)
	GetCardActivity(ctx context.Context, fundingSourceUUID string) (enzona.CardActivity, error)
}

// SyncError captures a structured sync issue suitable for both v1 errors and v2 errlist.
type SyncError struct {
	Code    string
	Message string
	Account string
}

// SyncAll fetches EnZona cards and their latest balances/operations, persisting snapshots in the store.
// Partial card failures do not abort the sync; they are returned as SyncErrors so clients still receive healthy accounts.
func SyncAll(ctx context.Context, api EnzonaAPI, st *store.Store) []SyncError {
	tokens, ok := st.GetTokens()
	if !ok || tokens.AccessToken == "" {
		return []SyncError{{
			Code:    "auth.required",
			Message: "EnZona session is not configured; run 'enzona-simplefin auth login'",
		}}
	}

	username := enzona.UsernameFromIDToken(tokens.IDToken)
	if username == "" {
		return []SyncError{{
			Code:    "auth.invalid_token",
			Message: "EnZona id_token is missing the 'sub' claim; re-run 'enzona-simplefin auth login'",
		}}
	}

	cards, err := api.GetCards(ctx, username)
	if err != nil {
		code := "sync.cards_failed"
		msg := fmt.Sprintf("Failed to list EnZona cards: %v", err)
		if errors.Is(err, enzona.ErrAuthRejected) {
			code = "auth.expired"
			msg = "EnZona session expired or was revoked; re-run 'enzona-simplefin auth login'"
		}
		return []SyncError{{Code: code, Message: msg}}
	}

	var syncErrs []SyncError
	now := time.Now().UTC().Unix()

	for _, card := range cards {
		activity, err := api.GetCardActivity(ctx, card.ID)
		if err != nil {
			code := "act.sync_failed"
			if errors.Is(err, enzona.ErrAuthRejected) {
				code = "auth.expired"
			}
			syncErrs = append(syncErrs, SyncError{
				Code:    code,
				Message: fmt.Sprintf("Failed to refresh card ****%s (%s): %v", card.Last4, card.BankName, err),
				Account: card.ID,
			})
			continue
		}

		currency := activity.Currency
		if currency == "" {
			currency = card.Currency
		}
		if currency == "" {
			currency = "CUP"
		}

		acc := store.StoredAccount{
			ID:             card.ID,
			Name:           formatAccountName(card),
			Last4:          card.Last4,
			BankCode:       card.BankCode,
			BankName:       card.BankName,
			Currency:       strings.ToUpper(currency),
			IsPrimary:      card.IsPrimary,
			BalanceMinor:   activity.BalanceMinor,
			AvailableMinor: activity.AvailableMinor,
			BalanceDate:    now,
		}

		txs := buildStoredTransactions(card.ID, activity.Operations)
		if err := st.UpsertAccountSnapshot(acc, txs); err != nil {
			syncErrs = append(syncErrs, SyncError{
				Code:    "store.write_failed",
				Message: fmt.Sprintf("Failed to persist card ****%s: %v", card.Last4, err),
				Account: card.ID,
			})
		}
	}

	return syncErrs
}

func formatAccountName(card enzona.BankCard) string {
	bank := strings.TrimSpace(card.BankName)
	if bank == "" {
		bank = "EnZona Card"
	}
	if card.Last4 != "" {
		return fmt.Sprintf("%s (*%s)", bank, card.Last4)
	}
	return bank
}

// buildStoredTransactions assigns deterministic IDs even when EnZona returns duplicate amounts on the same day.
func buildStoredTransactions(cardID string, ops []enzona.CardOperation) []store.StoredTransaction {
	seenCounts := make(map[string]int, len(ops))
	out := make([]store.StoredTransaction, 0, len(ops))

	for _, op := range ops {
		signedMinor := op.AmountMinor
		if op.Direction == enzona.DirectionDebit && signedMinor > 0 {
			signedMinor = -signedMinor
		}

		baseKey := fmt.Sprintf(
			"%s|%s|%s|%s|%s|%s|%s|%d",
			cardID,
			op.DateText,
			op.Direction,
			op.RawChannel,
			op.RawDesc,
			op.RawCode,
			op.MerchantAlias,
			signedMinor,
		)
		occ := seenCounts[baseKey]
		seenCounts[baseKey] = occ + 1

		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|#%d", baseKey, occ)))
		txID := "ez_" + hex.EncodeToString(sum[:12])

		desc, payee := op.HumanDescription()
		var memoParts []string
		if op.RawChannel != "" {
			memoParts = append(memoParts, "channel:"+op.RawChannel)
		}
		if op.RawCode != "" {
			memoParts = append(memoParts, "code:"+op.RawCode)
		}

		out = append(out, store.StoredTransaction{
			ID:          txID,
			Posted:      op.PostedAt.Unix(),
			AmountMinor: signedMinor,
			Description: desc,
			Payee:       payee,
			Memo:        strings.Join(memoParts, " "),
		})
	}
	return out
}
