package example

import "time"

const (
	defaultPage = 1
	defaultSize = 20
)

type pageQuery struct {
	Page int `form:"page" json:"page" binding:"omitempty,gte=1"`
	Size int `form:"size" json:"size" binding:"omitempty,gte=1,lte=100"`
}

func (q pageQuery) limit() int {
	if q.Size == 0 {
		return defaultSize
	}
	return q.Size
}

func (q pageQuery) page() int {
	if q.Page == 0 {
		return defaultPage
	}
	return q.Page
}

func (q pageQuery) offset() int {
	return (q.page() - 1) * q.limit()
}

type listResourcesQuery struct {
	pageQuery
	Tier ResourceTier `form:"tier" json:"tier" binding:"omitempty,oneof=tier_a tier_b tier_c"`
}

type listRequestsQuery struct {
	pageQuery
}

type idempotencyHeader struct {
	Key string `header:"Idempotency-Key" json:"Idempotency-Key" binding:"required,uuid" `
}

type createRequestBody struct {
	Lines []createLineBody `json:"lines" binding:"required,min=1,max=50,dive"`
}

type createLineBody struct {
	ResourceCode string `json:"resource_code" binding:"required,max=32"`
	Qty          int32  `json:"qty" binding:"required,gte=1,lte=1000"`
}

func (b createRequestBody) lines() []lineQty {
	out := make([]lineQty, 0, len(b.Lines))
	for _, l := range b.Lines {
		out = append(out, lineQty{code: l.ResourceCode, qty: l.Qty})
	}
	return out
}

type resourceResponse struct {
	Code      string       `json:"code"`
	Name      string       `json:"name"`
	Tier      ResourceTier `json:"tier"`
	Available int32        `json:"available"`
	UnitCents int64        `json:"unit_cents"`
	Discount  int32        `json:"discount"`
}

func toResourceResponse(r Resource) resourceResponse {
	return resourceResponse{
		Code:      r.Code,
		Name:      r.Name,
		Tier:      r.Tier,
		Available: r.Available,
		UnitCents: r.UnitCents,
		Discount:  r.Discount,
	}
}

type requestResponse struct {
	ID          string         `json:"id"`
	Requester   string         `json:"requester"`
	Status      RequestStatus  `json:"status"`
	AmountCents int64          `json:"amount_cents"`
	Currency    string         `json:"currency"`
	HasReceipt  bool           `json:"has_receipt"`
	Lines       []lineResponse `json:"lines"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

type lineResponse struct {
	ResourceCode string `json:"resource_code"`
	Qty          int32  `json:"qty"`
	UnitCents    int64  `json:"unit_cents"`
	Discount     int32  `json:"discount"`
	TotalCents   int64  `json:"total_cents"`
}

func toRequestResponse(r Request) requestResponse {
	lines := make([]lineResponse, 0, len(r.RequestLines))
	for _, l := range r.RequestLines {
		lines = append(lines, lineResponse{
			ResourceCode: l.ResourceCode,
			Qty:          l.Qty,
			UnitCents:    l.UnitCents,
			Discount:     l.Discount,
			TotalCents:   l.TotalCents,
		})
	}
	return requestResponse{
		ID:          r.ID,
		Requester:   r.Requester,
		Status:      r.Status,
		AmountCents: r.AmountCents,
		Currency:    r.Currency,
		HasReceipt:  r.ReceiptKey != "",
		Lines:       lines,
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
	}
}

type receiptResponse struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}
