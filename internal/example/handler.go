package example

import (
	"context"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/http/bind"
	"gin-boilerplate/internal/http/reqctx"
	"gin-boilerplate/internal/http/response"
)

const anonymous = "anonymous"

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

func requester(ctx context.Context) string {
	if sub := reqctx.Subject(ctx); sub != "" {
		return sub
	}
	return anonymous
}
