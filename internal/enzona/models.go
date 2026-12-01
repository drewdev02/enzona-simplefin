package enzona

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// LenientText tolerates EnZona backend fields that arrive as string, number, bool(false), or null.
type LenientText struct {
	Value string
}

// UnmarshalJSON decodes any primitive JSON value into a normalized string, treating null and false as empty.
func (lt *LenientText) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		lt.Value = ""
		return nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		lt.Value = ""
		return nil
	}
	if bytes.Equal(trimmed, []byte("true")) {
		lt.Value = "true"
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if strings.EqualFold(s, "false") || strings.EqualFold(s, "null") {
			lt.Value = ""
			return nil
		}
		lt.Value = s
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(trimmed, &num); err == nil {
		lt.Value = num.String()
		return nil
	}
	lt.Value = ""
	return nil
}

// CardsEnvelopeDto wraps the card list returned by GET /coremz/1.0.2/card/username/{username}.
type CardsEnvelopeDto struct {
	Card []CardDto `json:"card"`
}

// CardDto mirrors the subset of fields returned by EnZona's card listing endpoint.
type CardDto struct {
	FundingSourceUUID LenientText `json:"funding_source_uuid"`
	Last4             LenientText `json:"last4"`
	Cardholder        LenientText `json:"cardholder"`
	ExpDate           LenientText `json:"expdate"`
	Currency          LenientText `json:"currency"`
	BankCode          LenientText `json:"bank_code"`
	BankName          LenientText `json:"bank_name"`
	PrimarySource     LenientText `json:"primary_source"`
	CreateAt          LenientText `json:"create_at"`
	Bin               LenientText `json:"bin"`
}

// CardActivityDto mirrors GET /coremz/1.0.2/api/balance/lastOperations/{funding_source_uuid}.
type CardActivityDto struct {
	Operation        json.RawMessage `json:"operation"`
	Balance          LenientText     `json:"balance"`
	BalanceAvailable LenientText     `json:"balance_available"`
	Currency         LenientText     `json:"currency"`
	BankAccount      LenientText     `json:"bank_account"`
	StatusCode       LenientText     `json:"status_code"`
	StatusDenom      LenientText     `json:"status_denom"`
	Fault            json.RawMessage `json:"fault"`
}

// OperationDto mirrors each element inside CardActivityDto.Operation.
type OperationDto struct {
	OperationDate LenientText `json:"operationDate"`
	Action        LenientText `json:"action"`
	Channel       LenientText `json:"channel"`
	Description   LenientText `json:"description"`
	Amount        LenientText `json:"amount"`
	Codigo        LenientText `json:"codigo"`
	Alias         LenientText `json:"alias"`
}

// BankCard is the normalized domain representation of an EnZona card.
type BankCard struct {
	ID        string
	Last4     string
	Holder    string
	Currency  string
	BankCode  string
	BankName  string
	IsPrimary bool
	CreatedAt string
}

// CardOperation is a normalized single operation on a card.
type CardOperation struct {
	Kind          OperationKind
	Direction     OperationDirection
	AmountMinor   int64
	MerchantAlias string
	RawCode       string
	RawDesc       string
	RawChannel    string
	DateText      string
	PostedAt      time.Time
}

// CardActivity is the normalized balance + recent operations response for a card.
type CardActivity struct {
	BalanceMinor     *int64
	AvailableMinor   *int64
	Currency         string
	BankAccount      string
	Operations       []CardOperation
	SkippedCount     int
}

func (dto CardDto) ToDomain() (BankCard, bool) {
	last4 := dto.Last4.Value
	if last4 == "" {
		return BankCard{}, false
	}
	id := dto.FundingSourceUUID.Value
	if id == "" {
		id = last4
	}
	isPrimary := dto.PrimarySource.Value == "true" || dto.PrimarySource.Value == "1"
	return BankCard{
		ID:        id,
		Last4:     last4,
		Holder:    strings.ToUpper(dto.Cardholder.Value),
		Currency:  strings.ToUpper(dto.Currency.Value),
		BankCode:  dto.BankCode.Value,
		BankName:  dto.BankName.Value,
		IsPrimary: isPrimary,
		CreatedAt: dto.CreateAt.Value,
	}, true
}

// SortCardsForDisplay places the primary card first and then orders newest-first by create_at.
func SortCardsForDisplay(cards []BankCard) {
	sort.SliceStable(cards, func(i, j int) bool {
		if cards[i].IsPrimary != cards[j].IsPrimary {
			return cards[i].IsPrimary
		}
		return cards[i].CreatedAt > cards[j].CreatedAt
	})
}

func hasFault(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("false")) {
		return false
	}
	return true
}

// ToDomain converts a CardActivityDto into normalized CardActivity using Havana local time for date parsing.
func (dto CardActivityDto) ToDomain(loc *time.Location) CardActivity {
	if loc == nil {
		loc = time.UTC
	}
	cur := strings.ToUpper(dto.Currency.Value)

	var balancePtr *int64
	if bal, ok := ParseMinorUnits(dto.Balance.Value); ok {
		balancePtr = &bal
	}
	var availPtr *int64
	if avail, ok := ParseMinorUnits(dto.BalanceAvailable.Value); ok {
		availPtr = &avail
	}

	var ops []CardOperation
	skipped := 0

	trimmedOps := bytes.TrimSpace(dto.Operation)
	if len(trimmedOps) > 0 && trimmedOps[0] == '[' {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(trimmedOps, &rawItems); err == nil {
			for _, item := range rawItems {
				var opDto OperationDto
				if err := json.Unmarshal(item, &opDto); err != nil {
					skipped++
					continue
				}
				minor, ok := ParseMinorUnits(opDto.Amount.Value)
				if !ok {
					skipped++
					continue
				}
				action := ParseOperationAction(opDto.Action.Value)
				channel := ParseOperationChannel(opDto.Channel.Value)
				kind := ClassifyOperation(opDto.Description.Value, channel, action)
				dir := action.Direction()
				postedAt, okDate := ParseOperationDate(opDto.OperationDate.Value, loc)
				if !okDate {
					postedAt = time.Now().UTC()
				}
				ops = append(ops, CardOperation{
					Kind:          kind,
					Direction:     dir,
					AmountMinor:   minor,
					MerchantAlias: opDto.Alias.Value,
					RawCode:       opDto.Codigo.Value,
					RawDesc:       opDto.Description.Value,
					RawChannel:    opDto.Channel.Value,
					DateText:      opDto.OperationDate.Value,
					PostedAt:      postedAt,
				})
			}
		}
	}

	return CardActivity{
		BalanceMinor:   balancePtr,
		AvailableMinor: availPtr,
		Currency:       cur,
		BankAccount:    dto.BankAccount.Value,
		Operations:     ops,
		SkippedCount:   skipped,
	}
}

// ParseMinorUnits parses a decimal string (up to 2 significant decimals) into integer minor units without floats.
func ParseMinorUnits(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "eE") {
		return 0, false
	}

	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	if s == "" {
		return 0, false
	}

	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return 0, false
	}
	intPart := parts[0]
	fracPart := ""
	if len(parts) == 2 {
		fracPart = parts[1]
	}
	if intPart == "" && fracPart == "" {
		return 0, false
	}
	for _, r := range intPart {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	for _, r := range fracPart {
		if r < '0' || r > '9' {
			return 0, false
		}
	}

	var centsStr string
	switch len(fracPart) {
	case 0:
		centsStr = "00"
	case 1:
		centsStr = fracPart + "0"
	case 2:
		centsStr = fracPart
	default:
		for i := 2; i < len(fracPart); i++ {
			if fracPart[i] != '0' {
				return 0, false
			}
		}
		centsStr = fracPart[:2]
	}

	intTrimmed := strings.TrimLeft(intPart, "0")
	combined := intTrimmed + centsStr
	if intTrimmed == "" {
		combined = centsStr
	}

	val, err := strconv.ParseInt(combined, 10, 64)
	if err != nil {
		return 0, false
	}
	if neg {
		if val == math.MinInt64 {
			return 0, false
		}
		val = -val
	}
	return val, true
}

// FormatMinorUnits formats minor units as a fixed 2-decimal string suitable for SimpleFIN.
func FormatMinorUnits(minor int64) string {
	neg := minor < 0
	abs := uint64(minor)
	if neg {
		abs = uint64(-minor)
	}
	whole := abs / 100
	cents := abs % 100
	if neg {
		return fmt.Sprintf("-%d.%02d", whole, cents)
	}
	return fmt.Sprintf("%d.%02d", whole, cents)
}

// ParseOperationDate parses EnZona's dd/MM/yy and dd/MM/yyyy formats (plus ISO fallback).
func ParseOperationDate(raw string, loc *time.Location) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.UTC
	}
	for _, layout := range []string{"02/01/2006", "02/01/06", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			// Normalize to midday local time so UTC conversion does not shift the calendar day.
			return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, loc).UTC(), true
		}
	}
	return time.Time{}, false
}
