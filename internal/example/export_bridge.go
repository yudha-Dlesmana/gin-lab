//go:build testbridge

package example

import "context"

const (
	Currency        = currency
	MaxReceiptBytes = maxReceiptBytes
)

var (
	ErrSettlementRejected = errSettlementRejected
	ErrStorageDisabled    = errStorageDisable
)

type LineQty = lineQty

func Line(code string, qty int32) LineQty { return lineQty{code: code, qty: qty} }

func (l lineQty) Code() string { return l.code }
func (l lineQty) Qty() int32   { return l.qty }

func MergeLines(in ...LineQty) []LineQty { return mergeLines(in) }

func LineTotal(unitCents int64, qty, discount int32) int64 {
	return lineTotal(unitCents, qty, discount)
}

func NewLine(r Resource, qty int32) RequestLine { return newLine(r, qty) }

func RequestTotal(lines []RequestLine) int64 { return requestTotal(lines) }

func SortedByCode(lines []RequestLine) []RequestLine { return sortedByCode(lines) }

func ReceiptKey(requestID string) string { return receiptKey(requestID) }

func Cancellable(r Request) bool { return r.cancellable() }

func Page(page, size int) (limit, pg, offset int) {
	q := pageQuery{Page: page, Size: size}
	return q.limit(), q.page(), q.offset()
}

func Requester(ctx context.Context) string { return requester(ctx) }

func Rejected(status int) bool { return rejected(status) }

type SettlementBody = settlementRequest

func SettlementFor(id, requester string, amount int64, cur string) SettlementBody {
	return settlementRequest{RequestID: id, Requester: requester, AmountCents: amount, Currency: cur}
}

type RequestCreatedEvent = requestCreated

func NewRequestCreated(req Request, key string) RequestCreatedEvent {
	return newRequestCreated(req, key)
}

type RequestCancelledEvent = requestCancelled

func NewRequestCancelled(req Request) RequestCancelledEvent {
	return newRequestCancelled(req)
}
