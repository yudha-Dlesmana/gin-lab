package example

import (
	"cmp"
	"slices"
)

const currency = "IDR"

type lineQty struct {
	code string
	qty  int32
}

func mergeLines(in []lineQty) []lineQty {
	sum := make(map[string]int32, len(in))
	for _, l := range in {
		sum[l.code] += l.qty
	}

	out := make([]lineQty, 0, len(sum))
	for code, qty := range sum {
		out = append(out, lineQty{code: code, qty: qty})
	}
	slices.SortFunc(out, func(a, b lineQty) int {
		return cmp.Compare(a.code, b.code)
	})

	return out
}

func lineTotal(unitCents int64, qty, discount int32) int64 {
	gross := unitCents * int64(qty)

	return gross - gross*int64(discount)/100
}

func newLine(r Resource, qty int32) RequestLine {
	return RequestLine{
		ResourceCode: r.Code,
		Qty:          qty,
		UnitCents:    r.UnitCents,
		Discount:     r.Discount,
		TotalCents:   lineTotal(r.UnitCents, qty, r.Discount),
	}
}

func requestTotal(lines []RequestLine) int64 {
	var total int64
	for _, l := range lines {
		total += l.TotalCents
	}

	return total
}

func sortedByCode(lines []RequestLine) []RequestLine {
	out := slices.Clone(lines)
	slices.SortFunc(out, func(a, b RequestLine) int {
		return cmp.Compare(a.ResourceCode, b.ResourceCode)
	})

	return out
}

func receiptKey(requestID string) string {
	return "receipts/" + requestID
}

func (r *Request) cancellable() bool {
	return r.Status == RequestStatusPending
}
