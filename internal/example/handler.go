package example

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/http/bind"
	"gin-boilerplate/internal/http/reqctx"
	"gin-boilerplate/internal/http/response"
)

type ResourceHandler struct {
	svc *Service
}

func NewResourceHandler(svc *Service) *ResourceHandler {
	return &ResourceHandler{svc: svc}
}

func (h *ResourceHandler) List(c *gin.Context) {
	var q listResourcesQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Error(c, bind.Error(err))
		return
	}

	items, total, err := h.svc.ListResources(c.Request.Context(), q)
	if err != nil {
		response.Error(c, err)
		return
	}

	out := make([]resourceResponse, 0, len(items))
	for _, r := range items {
		out = append(out, toResourceResponse(r))
	}

	response.Paginated(
		c, out,
		response.Meta{
			Page:  q.page(),
			Size:  q.limit(),
			Total: total,
		},
	)
}

func (h *ResourceHandler) Get(c *gin.Context) {
	r, err := h.svc.GetResource(c.Request.Context(), c.Param("code"))
	if err != nil {
		response.Error(c, err)
		return
	}

	response.OK(c, toResourceResponse(r))
}

const anonymous = "anonymous"

const maxReceiptBytes = 5 << 20

var receiptTypes = map[string]bool{
	"image/png":       true,
	"image/jpeg":      true,
	"application/pdf": true,
}

type RequestHandler struct {
	svc *Service
}

func NewRequestHandler(svc *Service) *RequestHandler {
	return &RequestHandler{svc: svc}
}

func (h *RequestHandler) Create(c *gin.Context) {
	var header idempotencyHeader
	if err := c.ShouldBindHeader(&header); err != nil {
		response.Error(c, bind.Error(err))
		return
	}

	var body createRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, bind.Error(err))
		return
	}

	ctx := c.Request.Context()
	req, replayed, err := h.svc.CreateRequest(ctx, requester(ctx), header.Key, body.lines())
	if err != nil {
		response.Error(c, err)
		return
	}

	if replayed {
		response.OK(c, toRequestResponse(req))
		return
	}

	response.Created(c, toRequestResponse(req))
}

func (h *RequestHandler) List(c *gin.Context) {
	var q listRequestsQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Error(c, bind.Error(err))
		return
	}

	ctx := c.Request.Context()
	items, total, err := h.svc.ListRequests(ctx, requester(ctx), q)
	if err != nil {
		response.Error(c, err)
		return
	}

	out := make([]requestResponse, 0, len(items))
	for _, r := range items {
		out = append(out, toRequestResponse(r))
	}

	response.Paginated(
		c, out,
		response.Meta{
			Page:  q.page(),
			Size:  q.limit(),
			Total: total,
		},
	)
}

func (h *RequestHandler) Get(c *gin.Context) {
	ctx := c.Request.Context()
	req, err := h.svc.GetRequest(ctx, c.Param("id"), requester(ctx))
	if err != nil {
		response.Error(c, err)
		return
	}

	response.OK(c, toRequestResponse(req))
}

func (h *RequestHandler) UploadReceipt(c *gin.Context) {
	fh, err := c.FormFile("file")
	if errors.Is(err, http.ErrMissingFile) {
		response.Error(c, apperror.ValidationFields("request validation failed", []apperror.FieldError{
			{Field: "file", Message: "file is a required field"},
		}))
		return
	}
	if err != nil {
		response.Error(c, bind.Error(err))
		return
	}
	if fh.Size > maxReceiptBytes {
		response.Error(c, apperror.PayloadTooLarge("receipt is larger than 5 MiB", nil))
		return
	}

	f, err := fh.Open()
	if err != nil {
		response.Error(c, apperror.Internal(err))
		return
	}
	defer f.Close()

	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		response.Error(c, apperror.Internal(err))
		return
	}
	contentType := http.DetectContentType(head[:n])
	if !receiptTypes[contentType] {
		response.Error(c, apperror.ValidationFields("request validation failed", []apperror.FieldError{
			{Field: "file", Message: "file must be a PNG, JPEG or PDF"},
		}))
		return
	}
	ctx := c.Request.Context()
	body := io.MultiReader(bytes.NewReader(head[:n]), f)
	url, expires, err := h.svc.UploadReceipt(ctx, c.Param("id"), requester(ctx), body, fh.Size, contentType)
	if err != nil {
		response.Error(c, err)
		return
	}

	response.OK(c, receiptResponse{URL: url, ExpiresAt: expires})
}

func (h *RequestHandler) Cancel(c *gin.Context) {
	ctx := c.Request.Context()
	req, err := h.svc.CancelRequest(ctx, c.Param("id"), requester(ctx))
	if err != nil {
		response.Error(c, err)
		return
	}

	response.OK(c, toRequestResponse(req))
}

func requester(ctx context.Context) string {
	if sub := reqctx.Subject(ctx); sub != "" {
		return sub
	}
	return anonymous
}
