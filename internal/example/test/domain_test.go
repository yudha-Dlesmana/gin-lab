package example_test

import (
	"context"
	"slices"
	"testing"

	. "gin-boilerplate/internal/example"
	"gin-boilerplate/internal/http/reqctx"
)

func TestMergeLinesSumsDuplicatesAndSortsByCode(t *testing.T) {
	got := MergeLines(Line("c-002", 1), Line("b-001", 3), Line("c-002", 1), Line("a-001", 2))

	want := []struct {
		code string
		qty  int32
	}{{"a-001", 2}, {"b-001", 3}, {"c-002", 2}}

	if len(got) != len(want) {
		t.Fatalf("merged %d lines, want %d: %v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].Code() != w.code || got[i].Qty() != w.qty {
			t.Errorf("line %d = %s×%d, want %s×%d: rows must be locked in one order or two "+
				"requests naming the same codes deadlock each other", i, got[i].Code(), got[i].Qty(), w.code, w.qty)
		}
	}
}

func TestMergeLinesOrderDoesNotDependOnInputOrder(t *testing.T) {
	a := MergeLines(Line("a-001", 1), Line("c-001", 1))
	b := MergeLines(Line("c-001", 1), Line("a-001", 1))

	for i := range a {
		if a[i].Code() != b[i].Code() {
			t.Fatalf("opposite inputs merged to %v and %v: the lock order follows the client", a, b)
		}
	}
}

func TestLineTotal(t *testing.T) {
	cases := map[string]struct {
		unit          int64
		qty, discount int32
		want          int64
	}{
		"no discount":                 {150000, 2, 0, 300000},
		"discount applied to gross":   {45000, 3, 5, 128250},
		"thirty-three percent":        {12500, 3, 33, 25125},
		"full discount":               {5000, 1, 100, 0},
		"fraction kept by the seller": {99, 1, 50, 50},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := LineTotal(c.unit, c.qty, c.discount); got != c.want {
				t.Errorf("LineTotal(%d, %d, %d%%) = %d, want %d", c.unit, c.qty, c.discount, got, c.want)
			}
		})
	}
}

func TestNewLineCopiesPriceAndDiscountFromTheResource(t *testing.T) {
	line := NewLine(Resource{Code: "b-002", UnitCents: 99000, Discount: 10}, 2)

	if line.ResourceCode != "b-002" || line.UnitCents != 99000 || line.Discount != 10 || line.Qty != 2 {
		t.Errorf("line = %+v: price and discount must come from the resource row, never from the client", line)
	}
	if line.TotalCents != 178200 {
		t.Errorf("TotalCents = %d, want 178200", line.TotalCents)
	}
}

func TestRequestTotalSumsLineTotals(t *testing.T) {
	lines := []RequestLine{{TotalCents: 128250}, {TotalCents: 16750}}

	if got := RequestTotal(lines); got != 145000 {
		t.Errorf("RequestTotal = %d, want 145000", got)
	}
}

func TestSortedByCodeLeavesTheInputAlone(t *testing.T) {
	in := []RequestLine{{ResourceCode: "c-001"}, {ResourceCode: "a-001"}}

	out := SortedByCode(in)

	if out[0].ResourceCode != "a-001" || out[1].ResourceCode != "c-001" {
		t.Errorf("SortedByCode = %v, want a-001 before c-001", out)
	}
	if in[0].ResourceCode != "c-001" {
		t.Error("SortedByCode reordered its argument: the caller's request lines changed order")
	}
}

func TestOnlyAPendingRequestIsCancellable(t *testing.T) {
	for _, s := range []RequestStatus{RequestStatusPending, RequestStatusSettled, RequestStatusFailed, RequestStatusCancelled} {
		want := s == RequestStatusPending
		if got := Cancellable(Request{Status: s}); got != want {
			t.Errorf("Cancellable(%s) = %v, want %v", s, got, want)
		}
	}
}

func TestReceiptKeyIsOnePerRequest(t *testing.T) {
	if got := ReceiptKey("abc"); got != "receipts/abc" {
		t.Errorf("ReceiptKey = %q, want receipts/abc: a re-upload has to overwrite the same object", got)
	}
}

func TestPageDefaultsAndOffset(t *testing.T) {
	cases := map[string]struct{ page, size, limit, pg, offset int }{
		"defaults":   {0, 0, 20, 1, 0},
		"third page": {3, 7, 7, 3, 14},
		"size only":  {0, 50, 50, 1, 0},
	}
	for name, c := range cases {
		limit, pg, offset := Page(c.page, c.size)
		if limit != c.limit || pg != c.pg || offset != c.offset {
			t.Errorf("%s: Page(%d, %d) = (%d, %d, %d), want (%d, %d, %d)",
				name, c.page, c.size, limit, pg, offset, c.limit, c.pg, c.offset)
		}
	}
}

func TestRequesterFallsBackToAnonymousWithoutASubject(t *testing.T) {
	if got := Requester(context.Background()); got != "anonymous" {
		t.Errorf("Requester without a subject = %q, want anonymous", got)
	}
	if got := Requester(reqctx.WithSubject(context.Background(), "user-a")); got != "user-a" {
		t.Errorf("Requester with a subject = %q, want user-a", got)
	}
}

func TestTheCreatedEventCarriesWhatTheConsumerNeeds(t *testing.T) {
	req := Request{
		ID: "r1", Requester: "u1", Currency: Currency,
		RequestLines: []RequestLine{{ResourceCode: "a-001", Qty: 2}, {ResourceCode: "c-002", Qty: 1}},
	}

	e := NewRequestCreated(req, "key-1")

	if e.RequestID != "r1" || e.Requester != "u1" || e.IdempotencyKey != "key-1" || e.Currency != Currency {
		t.Errorf("event = %+v", e)
	}
	codes := []string{}
	for _, l := range e.Lines {
		codes = append(codes, l.ResourceCode)
	}
	if !slices.Equal(codes, []string{"a-001", "c-002"}) {
		t.Errorf("event lines = %v, want a-001, c-002", codes)
	}
}

func TestTheCancelledEventNamesTheRequestAndItsLines(t *testing.T) {
	e := NewRequestCancelled(Request{ID: "r1", RequestLines: []RequestLine{{ResourceCode: "a-001", Qty: 2}}})
	if e.RequestID != "r1" || len(e.Lines) != 1 || e.Lines[0].ResourceCode != "a-001" || e.Lines[0].Qty != 2 {
		t.Errorf("event = %+v", e)
	}
}
