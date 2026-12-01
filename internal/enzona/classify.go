package enzona

import "strings"

type OperationDirection string

const (
	DirectionDebit  OperationDirection = "DEBIT"
	DirectionCredit OperationDirection = "CREDIT"
)

type OperationAction string

const (
	ActionDebit  OperationAction = "DB"
	ActionCredit OperationAction = "CR"
)

func ParseOperationAction(raw string) OperationAction {
	return OperationAction(raw)
}

func (a OperationAction) Direction() OperationDirection {
	if a == ActionCredit {
		return DirectionCredit
	}
	return DirectionDebit
}

type OperationChannel string

const (
	ChannelReversal OperationChannel = "REV"
	ChannelEvent    OperationChannel = "EV"
	ChannelPos      OperationChannel = "POS"
	ChannelEnzona   OperationChannel = "ENZ"
)

func ParseOperationChannel(raw string) OperationChannel {
	return OperationChannel(raw)
}

type OperationKind string

const (
	KindTransfer        OperationKind = "TRANSFER"
	KindCardActivation  OperationKind = "CARD_ACTIVATION"
	KindMerchantPayment OperationKind = "MERCHANT_PAYMENT"
	KindPosPayment      OperationKind = "POS_PAYMENT"
	KindWithdrawal      OperationKind = "WITHDRAWAL"
	KindCredit          OperationKind = "CREDIT"
	KindPayroll         OperationKind = "PAYROLL"
	KindReversal        OperationKind = "REVERSAL"
	KindEtecsaPayment   OperationKind = "ETECSA_PAYMENT"
	KindMicroTopup      OperationKind = "MICRO_TOPUP"
	KindMobileTopup     OperationKind = "MOBILE_TOPUP"
	KindNautaTopup      OperationKind = "NAUTA_TOPUP"
	KindOwnTopup        OperationKind = "OWN_TOPUP"
	KindUnknown         OperationKind = "UNKNOWN"
)

var telephonyCodes = []string{
	"TEL", "MREC", "MRG", "RECA", "RMV", "MOVI", "NAU", "RNT", "PCU", "RPP", "PROP",
}

// ClassifyOperation ports the exact classification rules decoded from EnZona's mobile app.
func ClassifyOperation(description string, channel OperationChannel, action OperationAction) OperationKind {
	d := description
	if d == "" {
		switch {
		case channel == ChannelReversal:
			return KindReversal
		case channel == ChannelEvent && action == ActionCredit:
			return KindPayroll
		case action == ActionDebit && channel == ChannelPos:
			return KindPosPayment
		case action == ActionDebit:
			return KindWithdrawal
		default:
			return KindCredit
		}
	}

	if d == "TRF" || d == "TRAN" {
		return KindTransfer
	}
	if channel == ChannelEnzona && strings.Contains(d, "TR EZ") {
		return KindCardActivation
	}

	hasTelephony := false
	for _, code := range telephonyCodes {
		if strings.Contains(d, code) {
			hasTelephony = true
			break
		}
	}
	if !hasTelephony {
		return KindMerchantPayment
	}

	switch {
	case strings.Contains(d, "TEL"):
		return KindEtecsaPayment
	case strings.Contains(d, "MREC") || strings.Contains(d, "MRG"):
		return KindMicroTopup
	case strings.Contains(d, "RECA") || strings.Contains(d, "RMV") || d == "MOVI":
		return KindMobileTopup
	case strings.Contains(d, "NAU") || strings.Contains(d, "RNT"):
		return KindNautaTopup
	case strings.Contains(d, "PCU") || strings.Contains(d, "RPP") || strings.Contains(d, "PROP"):
		return KindOwnTopup
	default:
		return KindUnknown
	}
}

// HumanDescription builds a clean SimpleFIN transaction description and optional payee.
func (op CardOperation) HumanDescription() (description string, payee string) {
	label := kindLabel(op.Kind)
	if op.MerchantAlias != "" {
		payee = op.MerchantAlias
		if label != "" && op.Kind != KindMerchantPayment {
			return label + " - " + op.MerchantAlias, payee
		}
		return op.MerchantAlias, payee
	}
	if label != "" {
		if op.RawDesc != "" && op.RawDesc != label {
			return label + " (" + op.RawDesc + ")", ""
		}
		return label, ""
	}
	if op.RawDesc != "" {
		return op.RawDesc, ""
	}
	return "EnZona Operation", ""
}

func kindLabel(kind OperationKind) string {
	switch kind {
	case KindTransfer:
		return "Transfer"
	case KindCardActivation:
		return "Card Activation"
	case KindMerchantPayment:
		return "Merchant Payment"
	case KindPosPayment:
		return "POS Payment"
	case KindWithdrawal:
		return "Withdrawal"
	case KindCredit:
		return "Credit"
	case KindPayroll:
		return "Payroll"
	case KindReversal:
		return "Reversal"
	case KindEtecsaPayment:
		return "ETECSA Payment"
	case KindMicroTopup:
		return "Micro Top-up"
	case KindMobileTopup:
		return "Mobile Top-up"
	case KindNautaTopup:
		return "Nauta Top-up"
	case KindOwnTopup:
		return "Own Account Top-up"
	default:
		return "Operation"
	}
}
