package simplefin

// InfoResponse mirrors GET /info per the SimpleFIN protocol specification.
type InfoResponse struct {
	Versions []string `json:"versions"`
}

// Organization represents a financial institution in SimpleFIN v1.
type Organization struct {
	Domain  string `json:"domain,omitempty"`
	SfinURL string `json:"sfin-url"`
	Name    string `json:"name,omitempty"`
	URL     string `json:"url,omitempty"`
	ID      string `json:"id,omitempty"`
}

// Connection represents a backing institution connection in SimpleFIN v2.
type Connection struct {
	ConnID  string `json:"conn_id"`
	Name    string `json:"name"`
	OrgID   string `json:"org_id,omitempty"`
	OrgURL  string `json:"org_url,omitempty"`
	SfinURL string `json:"sfin_url,omitempty"`
}

// Transaction represents a single financial transaction in SimpleFIN v1/v2.
type Transaction struct {
	ID           string `json:"id"`
	Posted       int64  `json:"posted"`
	Amount       string `json:"amount"`
	Description  string `json:"description"`
	Payee        string `json:"payee,omitempty"`
	Memo         string `json:"memo,omitempty"`
	TransactedAt int64  `json:"transacted_at,omitempty"`
}

// Account represents a financial account in SimpleFIN v1 or v2.
type Account struct {
	Org              *Organization `json:"org,omitempty"`
	ConnID           string        `json:"conn_id,omitempty"`
	ID               string        `json:"id"`
	Name             string        `json:"name"`
	Currency         string        `json:"currency"`
	Balance          string        `json:"balance"`
	AvailableBalance string        `json:"available-balance,omitempty"`
	BalanceDate      int64         `json:"balance-date"`
	Transactions     []Transaction `json:"transactions,omitempty"`
}

// ErrItem represents a structured error entry in SimpleFIN v2 errlist.
type ErrItem struct {
	Code    string `json:"code"`
	Message string `json:"msg"`
	ConnID  string `json:"conn_id,omitempty"`
	Account string `json:"account,omitempty"`
}

// AccountSetV1 is the SimpleFIN v1 /accounts response payload.
type AccountSetV1 struct {
	Errors   []string  `json:"errors"`
	Accounts []Account `json:"accounts"`
}

// AccountSetV2 is the SimpleFIN v2 /accounts response payload.
type AccountSetV2 struct {
	ErrList     []ErrItem    `json:"errlist"`
	Connections []Connection `json:"connections"`
	Accounts    []Account    `json:"accounts"`
}
