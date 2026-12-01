package enzona

import (
	"encoding/json"
	"testing"
	"time"
)

func TestParseAndFormatMinorUnits(t *testing.T) {
	cases := []struct {
		raw   string
		want  int64
		ok    bool
		fmtAs string
	}{
		{"1565.15", 156515, true, "1565.15"},
		{"-324.5", -32450, true, "-324.50"},
		{"0.05", 5, true, "0.05"},
		{"100", 10000, true, "100.00"},
		{"12.3400", 1234, true, "12.34"},
		{"12.345", 0, false, ""},
		{"1e5", 0, false, ""},
		{"", 0, false, ""},
	}
	for _, tc := range cases {
		got, ok := ParseMinorUnits(tc.raw)
		if ok != tc.ok {
			t.Fatalf("ParseMinorUnits(%q) ok=%v, want %v", tc.raw, ok, tc.ok)
		}
		if ok {
			if got != tc.want {
				t.Fatalf("ParseMinorUnits(%q)=%d, want %d", tc.raw, got, tc.want)
			}
			if formatted := FormatMinorUnits(got); formatted != tc.fmtAs {
				t.Fatalf("FormatMinorUnits(%d)=%q, want %q", got, formatted, tc.fmtAs)
			}
		}
	}
}

func TestParseOperationDate(t *testing.T) {
	loc := time.FixedZone("CST", -5*3600)
	d1, ok := ParseOperationDate("15/10/26", loc)
	if !ok || d1.Year() != 2026 || d1.Month() != 10 || d1.Day() != 15 {
		t.Fatalf("unexpected parse for 15/10/26: %v ok=%v", d1, ok)
	}
	d2, ok := ParseOperationDate("25/09/2026", loc)
	if !ok || d2.Year() != 2026 || d2.Month() != 9 || d2.Day() != 25 {
		t.Fatalf("unexpected parse for 25/09/2026: %v ok=%v", d2, ok)
	}
}

func TestLenientCardAndActivityDecode(t *testing.T) {
	payload := `{
		"operation": [
			{"operationDate":"15/10/26","action":"DB","channel":"ATM","description":"TRF","amount":"880.00","codigo":"","alias":false},
			{"operationDate":"14/10/26","action":"CR","channel":"EV","description":"","amount":2500.5,"codigo":null,"alias":""},
			{"operationDate":"14/10/26","action":"DB","channel":"POS","description":"NAU","amount":"bad"}
		],
		"currency":"cup",
		"balance":1565.15,
		"balance_available":"1565.15",
		"fault":null
	}`
	var dto CardActivityDto
	if err := json.Unmarshal([]byte(payload), &dto); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	act := dto.ToDomain(time.UTC)
	if act.Currency != "CUP" {
		t.Fatalf("currency=%q, want CUP", act.Currency)
	}
	if act.BalanceMinor == nil || *act.BalanceMinor != 156515 {
		t.Fatalf("balance=%v, want 156515", act.BalanceMinor)
	}
	if len(act.Operations) != 2 || act.SkippedCount != 1 {
		t.Fatalf("ops=%d skipped=%d, want 2 and 1", len(act.Operations), act.SkippedCount)
	}
	if act.Operations[0].Kind != KindTransfer || act.Operations[0].MerchantAlias != "" {
		t.Fatalf("unexpected op0: %+v", act.Operations[0])
	}
	if act.Operations[1].Kind != KindPayroll || act.Operations[1].Direction != DirectionCredit {
		t.Fatalf("unexpected op1: %+v", act.Operations[1])
	}
}

func TestClassifyOperation(t *testing.T) {
	cases := []struct {
		desc    string
		channel OperationChannel
		action  OperationAction
		want    OperationKind
	}{
		{"TRF", ChannelEnzona, ActionDebit, KindTransfer},
		{"NAU", ChannelEnzona, ActionDebit, KindNautaTopup},
		{"RECA", ChannelEnzona, ActionDebit, KindMobileTopup},
		{"", ChannelReversal, ActionCredit, KindReversal},
		{"", ChannelEvent, ActionCredit, KindPayroll},
		{"", ChannelPos, ActionDebit, KindPosPayment},
		{"", "ATM", ActionDebit, KindWithdrawal},
		{"CAFETERIA", ChannelPos, ActionDebit, KindMerchantPayment},
	}
	for _, tc := range cases {
		if got := ClassifyOperation(tc.desc, tc.channel, tc.action); got != tc.want {
			t.Fatalf("ClassifyOperation(%q, %q, %q)=%v, want %v", tc.desc, tc.channel, tc.action, got, tc.want)
		}
	}
}
